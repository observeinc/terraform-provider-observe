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

func readMaskedComposite(t *testing.T, prior []interface{}, apiURL, apiHeader, apiBody, apiFragments string) *schema.ResourceData {
	t.Helper()
	var m rest.CompositeMonitorResource
	raw := `{"id":"41000100","label":"m","condition":"A","constituents":[],"actions":[{"action":{"id":"41000200","record":{"type":"Webhook","inline":true,"webhook":{"url":` +
		mustJSON(t, apiURL) + `,"method":"Post","headers":[{"header":"X-Key","value":` + mustJSON(t, apiHeader) +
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
	data := readMaskedComposite(t, prior, maskedSecretPlaceholder, maskedSecretPlaceholder, maskedSecretPlaceholder, `{"a":"`+maskedSecretPlaceholder+`","c":"`+maskedSecretPlaceholder+`"}`)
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
	data := readMaskedComposite(t, nil, maskedSecretPlaceholder, maskedSecretPlaceholder, maskedSecretPlaceholder, `{"a":"`+maskedSecretPlaceholder+`","c":"`+maskedSecretPlaceholder+`"}`)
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
	data := readMaskedComposite(t, prior, "https://new.example.com", "new-header", "new body", `{"new":1}`)
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url":             "https://new.example.com",
		"actions.0.action.0.webhook.0.headers.0.value": "new-header",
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
		"nested and repeated":    {`{"a":{"k":"` + m + `"},"b":["` + m + `"]}`, `{"b":["x"],"a":{"k":"y"}}`, `{"b":["x"],"a":{"k":"y"}}`},
		"other field changed":    {`{"a":"` + m + `","b":2}`, `{"a":"x","b":1}`, `{"a":"` + m + `","b":2}`},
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
		"verbatim when equivalent":    {`{"a":"` + m + `","b":"x"}`, `{"b": "x", "a": "a&b"}`, `{"b": "x", "a": "a&b"}`},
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

func TestCompositeMonitorMaskedWebhookIgnoresShiftedPrior(t *testing.T) {
	// The prior action at index 0 belongs to a different webhook (other method
	// and headers), as after an out-of-band reorder or removal.
	prior := webhookActions("https://hooks.example.com/other", "other-key", "{}", "")
	prior[0].(map[string]interface{})["action"].([]interface{})[0].(map[string]interface{})["webhook"].([]interface{})[0].(map[string]interface{})["method"] = "put"
	data := readMaskedComposite(t, prior, maskedSecretPlaceholder, maskedSecretPlaceholder, maskedSecretPlaceholder, `{}`)
	for _, key := range []string{
		"actions.0.action.0.webhook.0.url",
		"actions.0.action.0.webhook.0.headers.0.value",
	} {
		if got := data.Get(key); got != "" {
			t.Errorf("%s = %#v, want empty", key, got)
		}
	}
}

func TestCompositePriorHeaderValueNeedsUniqueName(t *testing.T) {
	prior := []interface{}{
		map[string]interface{}{"header": "A", "value": "1"},
		map[string]interface{}{"header": "A", "value": "2"},
		map[string]interface{}{"header": "B", "value": "3"},
	}
	cur := func(names ...string) []rest.MonitorActionWebhookHeader {
		var out []rest.MonitorActionWebhookHeader
		for _, n := range names {
			out = append(out, rest.MonitorActionWebhookHeader{Header: n})
		}
		return out
	}
	if got := compositePriorHeaderValue(prior, cur("B", "A", "A"), 0, "B"); got != "3" {
		t.Errorf("unique name moved: got %q", got)
	}
	if got := compositePriorHeaderValue(prior, cur("A", "A"), 5, "A"); got != "" {
		t.Errorf("duplicate name matched by name: got %q", got)
	}
}

func TestCompositeMonitorMaskedWebhookMatchesMethodCaseInsensitively(t *testing.T) {
	prior := webhookActions("https://hooks.example.com/secret", "secret-key", "{}", "")
	prior[0].(map[string]interface{})["action"].([]interface{})[0].(map[string]interface{})["webhook"].([]interface{})[0].(map[string]interface{})["method"] = "POST"
	data := readMaskedComposite(t, prior, maskedSecretPlaceholder, maskedSecretPlaceholder, "{}", `{}`)
	if got := data.Get("actions.0.action.0.webhook.0.url"); got != "https://hooks.example.com/secret" {
		t.Errorf("url = %#v, want the configured url", got)
	}
	if got := data.Get("actions.0.action.0.webhook.0.headers.0.value"); got != "secret-key" {
		t.Errorf("header value = %#v, want the configured value", got)
	}
}

func TestCompositeMonitorMaskedWebhookMatchesHeaderNamesCaseInsensitively(t *testing.T) {
	prior := webhookActions("https://hooks.example.com/secret", "secret-key", "{}", "")
	headers := prior[0].(map[string]interface{})["action"].([]interface{})[0].(map[string]interface{})["webhook"].([]interface{})[0].(map[string]interface{})["headers"].([]interface{})
	headers[0].(map[string]interface{})["header"] = "x-key"
	headers[1].(map[string]interface{})["header"] = "X-PLAIN"
	data := readMaskedComposite(t, prior, maskedSecretPlaceholder, maskedSecretPlaceholder, "{}", `{}`)
	if got := data.Get("actions.0.action.0.webhook.0.headers.0.value"); got != "secret-key" {
		t.Errorf("header value = %#v, want the configured value", got)
	}
}

func TestCompositePriorHeaderValueIgnoresNameCase(t *testing.T) {
	prior := []interface{}{map[string]interface{}{"header": "x-key", "value": "1"}}
	cur := []rest.MonitorActionWebhookHeader{{Header: "X-Key"}}
	if got := compositePriorHeaderValue(prior, cur, 0, "X-Key"); got != "1" {
		t.Errorf("same position: got %q", got)
	}
	if got := compositePriorHeaderValue(prior, cur, 3, "X-Key"); got != "1" {
		t.Errorf("by unique name: got %q", got)
	}
}
