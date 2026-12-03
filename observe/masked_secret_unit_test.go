package observe

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/observeinc/terraform-provider-observe/client/rest"
)

func webhookActions(url, keyValue, body, fragments string) []interface{} {
	return []interface{}{map[string]interface{}{
		"action": []interface{}{map[string]interface{}{
			"type": "webhook",
			"webhook": []interface{}{map[string]interface{}{
				"url": url, "method": "post", "body": body, "fragments": fragments,
				"headers": []interface{}{
					map[string]interface{}{"header": "X-Key", "value": keyValue},
					map[string]interface{}{"header": "X-Plain", "value": "plain"},
				},
			}},
		}},
	}}
}

func readMaskedComposite(t *testing.T, prior []interface{}, apiURL, apiBody, apiFragments string) *schema.ResourceData {
	t.Helper()
	var m rest.CompositeMonitorResource
	raw := `{"id":"41000100","label":"m","condition":"A","constituents":[],"actions":[{"action":{"id":"41000200","record":{"type":"Webhook","inline":true,"webhook":{"url":` +
		mustJSON(t, apiURL) + `,"method":"Post","headers":[{"header":"X-Key","value":` + mustJSON(t, apiURL) +
		`},{"header":"X-Plain","value":"plain"}],"body":` + mustJSON(t, apiBody) + `,"fragments":` + apiFragments + `}}},"levels":[],"sendEndNotifications":false}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]interface{}{}
	if prior != nil {
		cfg["actions"] = prior
	}
	data := schema.TestResourceDataRaw(t, resourceCompositeMonitor().Schema, cfg)
	if diags := compositeMonitorToResourceData(&m, data); diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	return data
}

func mustJSON(t *testing.T, v interface{}) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCompositeMonitorMaskedWebhookKeepsPriorValues(t *testing.T) {
	prior := webhookActions("https://hooks.example.com/secret", "key-123", `{"text":"hi"}`, `{"a":"b","other":1}`)
	data := readMaskedComposite(t, prior, maskedSecretPlaceholder, maskedSecretPlaceholder, `{"a":"`+maskedSecretPlaceholder+`","c":"`+maskedSecretPlaceholder+`"}`)
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url":              "https://hooks.example.com/secret",
		"actions.0.action.0.webhook.0.headers.0.value":  "key-123",
		"actions.0.action.0.webhook.0.headers.1.value":  "plain",
		"actions.0.action.0.webhook.0.body":             `{"text":"hi"}`,
		"actions.0.action.0.webhook.0.fragments":        `{"a":"b"}`,
		"actions.0.action.0.webhook.0.headers.0.header": "X-Key",
		"actions.0.action.0.webhook.0.method":           "post",
	} {
		if got := data.Get(key); got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}

func TestCompositeMonitorMaskedWebhookWithoutPriorValues(t *testing.T) {
	// Import: no prior state, so the placeholder must never reach state.
	data := readMaskedComposite(t, nil, maskedSecretPlaceholder, maskedSecretPlaceholder, `{"a":"`+maskedSecretPlaceholder+`","c":"`+maskedSecretPlaceholder+`"}`)
	for _, key := range []string{
		"actions.0.action.0.webhook.0.url",
		"actions.0.action.0.webhook.0.headers.0.value",
		"actions.0.action.0.webhook.0.body",
		"actions.0.action.0.webhook.0.fragments",
	} {
		if got := data.Get(key); got != "" {
			t.Errorf("%s = %#v, want empty", key, got)
		}
	}
	if got := data.Get("actions.0.action.0.webhook.0.headers.1.value"); got != "plain" {
		t.Errorf("unmasked header value = %#v, want plain", got)
	}
}

func TestCompositeMonitorUnmaskedWebhookTakesAPIValues(t *testing.T) {
	prior := webhookActions("https://old.example.com", "old", "old", `{"old":1}`)
	data := readMaskedComposite(t, prior, "https://new.example.com", "new body", `{"new":1}`)
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url":             "https://new.example.com",
		"actions.0.action.0.webhook.0.headers.0.value": "https://new.example.com",
		"actions.0.action.0.webhook.0.body":            "new body",
	} {
		if got := data.Get(key); got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}

func TestKeepIfMasked(t *testing.T) {
	if got := keepIfMasked(maskedSecretPlaceholder, "kept"); got != "kept" {
		t.Errorf("masked: got %q", got)
	}
	if got := keepIfMasked("real", "kept"); got != "real" {
		t.Errorf("unmasked: got %q", got)
	}
}

func TestKeepMaskedBody(t *testing.T) {
	m := maskedSecretPlaceholder
	for name, c := range map[string]struct{ api, prior, want string }{
		"whole body masked":      {m, `{"routing_key":"k"}`, `{"routing_key":"k"}`},
		"routing key masked":     {`{"routing_key": "` + m + `", "a": 1}`, `{"routing_key":"k"}`, `{"routing_key": "k", "a": 1}`},
		"no prior key":           {`{"routing_key":"` + m + `"}`, ``, ``},
		"slack body untouched":   {`{"text":"hi"}`, `{"text":"old"}`, `{"text":"hi"}`},
		"unmasked key untouched": {`{"routing_key":"real"}`, `{"routing_key":"k"}`, `{"routing_key":"real"}`},
		"non-JSON untouched":     {`text ` + m, `x`, `text ` + m},
	} {
		if got := keepMaskedBody(c.api, c.prior); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestKeepMaskedFragments(t *testing.T) {
	m := maskedSecretPlaceholder
	for name, c := range map[string]struct{ api, prior, want string }{
		"masked key takes prior":      {`{"a":"` + m + `"}`, `{"a":"real"}`, `{"a":"real"}`},
		"unmasked key kept":           {`{"a":"` + m + `","b":"plain"}`, `{"a":"x"}`, `{"a":"x","b":"plain"}`},
		"no prior drops masked key":   {`{"a":"` + m + `"}`, ``, ``},
		"unmasked untouched":          {`{ "a": "plain" }`, `{"a":"x"}`, `{ "a": "plain" }`},
		"non-object untouched":        {`"text"`, ``, `"text"`},
		"non-string prior value kept": {`{"n":"` + m + `"}`, `{"n":3}`, `{"n":3}`},
	} {
		if got := keepMaskedFragments(c.api, c.prior); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// Inline actions are recreated on every save, so the update request must carry
// the configured secrets, never the placeholder.
func TestCompositeMonitorUpdateRequestSendsConfiguredSecrets(t *testing.T) {
	data := schema.TestResourceDataRaw(t, resourceCompositeMonitor().Schema, map[string]interface{}{
		"name": "m", "condition": "A && B",
		"constituents": []interface{}{
			map[string]interface{}{"alias": "A", "monitor": "o:::monitorv2:1"},
			map[string]interface{}{"alias": "B", "monitor": "o:::monitorv2:2"},
		},
		"actions": webhookActions("https://hooks.example.com/secret", "key-123", "body", ""),
	})
	req, diags := newCompositeMonitorUpdateRequest(data)
	if diags.HasError() {
		t.Fatal(diags)
	}
	b, _ := json.Marshal(req)
	for _, want := range []string{"https://hooks.example.com/secret", "key-123"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("update request %s lacks %q", b, want)
		}
	}
	if strings.Contains(string(b), maskedSecretPlaceholder) {
		t.Errorf("update request contains placeholder: %s", b)
	}
}

func TestWebhookSecretsAreSensitive(t *testing.T) {
	webhook := monitorV2WebhookActionInput().Schema
	for _, k := range []string{"url", "body", "fragments"} {
		if !webhook[k].Sensitive {
			t.Errorf("webhook.%s is not Sensitive", k)
		}
	}
	if webhook["method"].Sensitive {
		t.Error("webhook.method should not be Sensitive")
	}
	if !monitorV2WebhookHeaderInput().Schema["value"].Sensitive {
		t.Error("header value is not Sensitive")
	}
	dsWebhook := monitorV2WebhookActionDatasource().Schema
	for _, k := range []string{"url", "body", "fragments"} {
		if !dsWebhook[k].Sensitive {
			t.Errorf("data source webhook.%s is not Sensitive", k)
		}
	}
	if !monitorV2WebhookHeaderDatasource().Schema["value"].Sensitive {
		t.Error("data source header value is not Sensitive")
	}
}
