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
