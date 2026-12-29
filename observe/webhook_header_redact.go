package observe

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
)

// keepMaskedWebhookHeaders restores each masked header value of w from the
// webhook at prefix in state or config. The url and method must match, as a
// stored secret belongs to the endpoint it is sent to. With no prior value, as
// on import, the mask stays and the next plan shows a diff.
func keepMaskedWebhookHeaders(w *gql.MonitorV2WebhookAction, data *schema.ResourceData, prefix string) {
	priorURL, _ := data.Get(prefix + "url").(string)
	priorMethod, _ := data.Get(prefix + "method").(string)
	if priorURL != w.Url || !strings.EqualFold(priorMethod, toSnake(string(w.Method))) {
		return
	}
	count, _ := data.Get(prefix + "headers.#").(int)
	for i := range w.Headers {
		h := &w.Headers[i]
		if h.Redact == nil || !*h.Redact || h.Value != redactedValue {
			continue
		}
		if value, ok := priorHeaderValue(data, prefix, count, i, h.Header); ok {
			h.Value = value
		}
	}
}

// priorHeaderValue prefers the header at the same position, then the first of
// that name, like the server does.
func priorHeaderValue(data *schema.ResourceData, prefix string, count, position int, name string) (string, bool) {
	match := func(i int) (string, bool) {
		path := fmt.Sprintf("%sheaders.%d.", prefix, i)
		priorName, _ := data.Get(path + "header").(string)
		value, _ := data.Get(path + "value").(string)
		return value, strings.EqualFold(priorName, name) && value != ""
	}
	if position < count {
		if value, ok := match(position); ok {
			return value, true
		}
	}
	for i := 0; i < count; i++ {
		if value, ok := match(i); ok {
			return value, true
		}
	}
	return "", false
}

// keepInlineRedact sets redact on the headers of an inline webhook that leave it
// unset, when a header of that name was redacted in any inline webhook in prior
// state. An inline action is saved as a new action, so the server has no stored
// choice to keep. Actions can be reordered and change url in one update, so this
// matches by name alone and errs towards redacting.
func keepInlineRedact(w *gql.MonitorV2WebhookActionInput, data *schema.ResourceData) {
	old, _ := data.GetChange("actions")
	rules, _ := old.([]interface{})
	for _, rule := range rules {
		webhook := firstBlock(firstBlock(rule, "action"), "webhook")
		headers, _ := webhook["headers"].([]interface{})
		keepPriorRedact(w, headers)
	}
}

// keepSharedRedact is keepInlineRedact for a shared action being recreated.
func keepSharedRedact(w *gql.MonitorV2WebhookActionInput, data *schema.ResourceData) {
	old, _ := data.GetChange("webhook")
	webhook := firstBlock(map[string]interface{}{"webhook": old}, "webhook")
	headers, _ := webhook["headers"].([]interface{})
	keepPriorRedact(w, headers)
}

func keepPriorRedact(w *gql.MonitorV2WebhookActionInput, priorHeaders []interface{}) {
	for _, header := range priorHeaders {
		prior, _ := header.(map[string]interface{})
		name, _ := prior["header"].(string)
		if redact, _ := prior["redact"].(bool); !redact {
			continue
		}
		for i := range w.Headers {
			if h := &w.Headers[i]; h.Redact == nil && strings.EqualFold(h.Header, name) {
				h.Redact = new(true)
			}
		}
	}
}

// firstBlock returns the first element of the block list at key.
func firstBlock(v interface{}, key string) map[string]interface{} {
	m, _ := v.(map[string]interface{})
	list, _ := m[key].([]interface{})
	if len(list) == 0 {
		return nil
	}
	first, _ := list[0].(map[string]interface{})
	return first
}

// configuredBool returns the bool written in configuration at the flatmap-style
// path, or nil when it is unset. data.Get cannot tell unset from false.
func configuredBool(data *schema.ResourceData, path string) *bool {
	v := data.GetRawConfig()
	for _, step := range strings.Split(path, ".") {
		if v.IsNull() || !v.IsKnown() {
			return nil
		}
		if i, err := strconv.Atoi(step); err == nil {
			if !v.Type().IsListType() || i >= v.LengthInt() {
				return nil
			}
			v = v.Index(cty.NumberIntVal(int64(i)))
			continue
		}
		if !v.Type().IsObjectType() || !v.Type().HasAttribute(step) {
			return nil
		}
		v = v.GetAttr(step)
	}
	if v.IsNull() || !v.IsKnown() || v.Type() != cty.Bool {
		return nil
	}
	b := v.True()
	return &b
}
