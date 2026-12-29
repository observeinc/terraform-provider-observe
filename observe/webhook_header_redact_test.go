package observe

import (
	"fmt"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
)

// actionDataWithHeaderRedact returns action data whose raw config holds one
// webhook header per element of redacts.
func actionDataWithHeaderRedact(t *testing.T, redacts ...cty.Value) *schema.ResourceData {
	t.Helper()
	res := resourceMonitorV2Action()
	state := &terraform.InstanceState{ID: "1", Attributes: map[string]string{
		"webhook.#":           "1",
		"webhook.0.headers.#": fmt.Sprint(len(redacts)),
	}}
	headers := make([]cty.Value, len(redacts))
	for i, redact := range redacts {
		state.Attributes[fmt.Sprintf("webhook.0.headers.%d.header", i)] = "Authorization"
		state.Attributes[fmt.Sprintf("webhook.0.headers.%d.value", i)] = "Bearer t"
		headers[i] = cty.ObjectVal(map[string]cty.Value{"redact": redact})
	}
	state.RawConfig = cty.ObjectVal(map[string]cty.Value{
		"webhook": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
			"headers": cty.ListVal(headers),
		})}),
	})
	return res.Data(state)
}

func TestNewMonitorV2WebhookHeaderInputRedact(t *testing.T) {
	data := actionDataWithHeaderRedact(t, cty.True, cty.False, cty.NullVal(cty.Bool))
	for i, want := range []string{"true", "false", "<nil>"} {
		header, diags := newMonitorV2WebhookHeaderInput(data, fmt.Sprintf("webhook.0.headers.%d.", i))
		if diags.HasError() {
			t.Fatal(diags)
		}
		got := "<nil>"
		if header.Redact != nil {
			got = fmt.Sprint(*header.Redact)
		}
		if got != want {
			t.Errorf("header %d: redact = %s, want %s", i, got, want)
		}
	}
}

func webhookWithMaskedHeaders() *gql.MonitorV2WebhookAction {
	redact := true
	return &gql.MonitorV2WebhookAction{
		Url:    "https://example.com/hook",
		Method: gql.MonitorV2HttpTypePost,
		Body:   "{}",
		Headers: []gql.MonitorV2WebhookHeader{
			{Header: "Authorization", Value: redactedValue, Redact: &redact},
			{Header: "X-Plain", Value: "plain"},
		},
	}
}

func priorWebhook(url string, headers ...string) map[string]interface{} {
	list := []interface{}{}
	for i := 0; i < len(headers); i += 2 {
		list = append(list, map[string]interface{}{"header": headers[i], "value": headers[i+1]})
	}
	return map[string]interface{}{"url": url, "method": "POST", "body": "{}", "headers": list}
}

func TestMonitorV2ActionReadKeepsMaskedHeader(t *testing.T) {
	const url = "https://example.com/hook"
	for name, tt := range map[string]struct {
		prior map[string]interface{}
		want  string
	}{
		"same position":         {priorWebhook(url, "Authorization", "Bearer t", "X-Plain", "plain"), "Bearer t"},
		"moved and other case":  {priorWebhook(url, "X-Plain", "plain", "authorization", "Bearer t"), "Bearer t"},
		"another url":           {priorWebhook("https://example.com/other", "Authorization", "Bearer t"), redactedValue},
		"another header":        {priorWebhook(url, "X-Other", "Bearer t"), redactedValue},
		"import keeps the mask": {nil, redactedValue},
	} {
		t.Run(name, func(t *testing.T) {
			raw := map[string]interface{}{}
			if tt.prior != nil {
				raw["webhook"] = []interface{}{tt.prior}
			}
			data := schema.TestResourceDataRaw(t, resourceMonitorV2Action().Schema, raw)
			action := &gql.MonitorV2Action{Id: "1", Type: gql.MonitorV2ActionTypeWebhook, Webhook: webhookWithMaskedHeaders()}
			if diags := monitorV2ActionToResourceData(action, data); diags.HasError() {
				t.Fatal(diags)
			}
			if got := data.Get("webhook.0.headers.0.value"); got != tt.want {
				t.Errorf("value = %q, want %q", got, tt.want)
			}
			if got := data.Get("webhook.0.headers.0.redact"); got != true {
				t.Errorf("redact = %v, want true", got)
			}
		})
	}
}

func TestKeepMaskedWebhookHeadersInline(t *testing.T) {
	data := schema.TestResourceDataRaw(t, resourceMonitorV2().Schema, map[string]interface{}{
		"actions": []interface{}{
			map[string]interface{}{"oid": "o:::monitorv2action:1"},
			map[string]interface{}{"action": []interface{}{map[string]interface{}{
				"type":    "webhook",
				"webhook": []interface{}{priorWebhook("https://example.com/hook", "Authorization", "Bearer t")},
			}}},
		},
	})
	for prefix, want := range map[string]string{
		"actions.1.action.0.webhook.0.": "Bearer t",
		"actions.0.action.0.webhook.0.": redactedValue,
	} {
		w := webhookWithMaskedHeaders()
		keepMaskedWebhookHeaders(w, data, prefix)
		if got := w.Headers[0].Value; got != want {
			t.Errorf("%s: value = %q, want %q", prefix, got, want)
		}
	}
}
