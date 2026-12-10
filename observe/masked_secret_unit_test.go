package observe

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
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
	prior := webhookActions("https://hooks.example.com/secret", "key-123", `{"text":"hi"}`, `{"a":"b","c":"d"}`)
	data := readMaskedComposite(t, prior, maskedSecretPlaceholder, maskedSecretPlaceholder, maskedSecretPlaceholder, `{"a":"`+maskedSecretPlaceholder+`","c":"`+maskedSecretPlaceholder+`"}`)
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url":              "https://hooks.example.com/secret",
		"actions.0.action.0.webhook.0.headers.0.value":  "key-123",
		"actions.0.action.0.webhook.0.headers.1.value":  "plain",
		"actions.0.action.0.webhook.0.body":             `{"text":"hi"}`,
		"actions.0.action.0.webhook.0.fragments":        `{"a":"b","c":"d"}`,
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
	if got := keepIfMasked(maskedSecretPlaceholder, maskedSecretPlaceholder); got != "" {
		t.Errorf("placeholder prior: got %q, want empty", got)
	}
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
		"routing key masked":     {`{"routing_key": "` + m + `", "a": 1}`, `{"routing_key":"k"}`, `{"a":1,"routing_key":"k"}`},
		"unchanged keeps prior":  {`{"routing_key": "` + m + `", "a": 1}`, `{"a":1,"routing_key":"k"}`, `{"a":1,"routing_key":"k"}`},
		"no prior key":           {`{"routing_key":"` + m + `"}`, ``, ``},
		"slack body untouched":   {`{"text":"hi"}`, `{"text":"old"}`, `{"text":"hi"}`},
		"unmasked key untouched": {`{"routing_key":"real"}`, `{"routing_key":"k"}`, `{"routing_key":"real"}`},
		"non-JSON with mask":     {`text ` + m, `x`, ``},
		"non-JSON no mask":       {`text`, `x`, `text`},
		"nested and repeated":    {`{"a":{"k":"` + m + `"},"b":["` + m + `"]}`, `{"b":["x"],"a":{"k":"y"}}`, `{"b":["x"],"a":{"k":"y"}}`},
		"other field changed":    {`{"a":"` + m + `","b":2}`, `{"a":"x","b":1}`, `{"a":"x","b":2}`},
		"nested key restored":    {`{"payload":{"routing_key":"` + m + `"},"b":2}`, `{"payload":{"routing_key":"k"},"b":1}`, `{"b":2,"payload":{"routing_key":"k"}}`},
		"nested key moved":       {`{"payload":{"routing_key":"` + m + `"}}`, `{"routing_key":"k"}`, ``},
		"nested key no prior":    {`{"a":[{"routing_key":"` + m + `"}]}`, ``, ``},
		"prior is placeholder":   {`{"routing_key":"` + m + `"}`, `{"routing_key":"` + m + `"}`, ``},
		"whole body, prior mask": {m, m, ``},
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
		"prior is placeholder":        {`{"a":"` + m + `","b":"x"}`, `{"a":"` + m + `"}`, `{"b":"x"}`},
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
	cur := func(names ...string) []string { return names }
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
	cur := []string{"X-Key"}
	if got := compositePriorHeaderValue(prior, cur, 0, "X-Key"); got != "1" {
		t.Errorf("same position: got %q", got)
	}
	if got := compositePriorHeaderValue(prior, cur, 3, "X-Key"); got != "1" {
		t.Errorf("by unique name: got %q", got)
	}
}

// Upgraded state may hold the placeholder an older provider stored. It is no
// prior value, so the placeholder does not survive a read.
func TestCompositeMonitorMaskedWebhookDropsPlaceholderPrior(t *testing.T) {
	m := maskedSecretPlaceholder
	prior := webhookActions(m, m, `{"routing_key":"`+m+`"}`, `{"a":"`+m+`"}`)
	data := readMaskedComposite(t, prior, m, m, `{"routing_key":"`+m+`"}`, `{"a":"`+m+`"}`)
	for _, key := range []string{
		"actions.0.action.0.webhook.0.url",
		"actions.0.action.0.webhook.0.headers.0.value",
		"actions.0.action.0.webhook.0.body",
	} {
		if got := data.Get(key); got != "" {
			t.Errorf("%s = %#v, want empty", key, got)
		}
	}
}

func readMaskedCompositeActions(t *testing.T, prior []interface{}, n int) *schema.ResourceData {
	t.Helper()
	var actions []string
	for i := 0; i < n; i++ {
		actions = append(actions, `{"action":{"id":"4100020`+strconv.Itoa(i)+`","record":{"type":"Webhook","inline":true,"webhook":{"url":"`+maskedSecretPlaceholder+
			`","method":"Post","headers":[],"body":"`+maskedSecretPlaceholder+`"}}},"levels":[],"sendEndNotifications":false}`)
	}
	var m rest.CompositeMonitorResource
	raw := `{"id":"41000100","label":"m","condition":"A","constituents":[],"actions":[` + strings.Join(actions, ",") + `]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	data := schema.TestResourceDataRaw(t, resourceCompositeMonitor().Schema, map[string]interface{}{"actions": prior})
	if diags := compositeMonitorToResourceData(&m, data); diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	return data
}

// Two webhooks of the same shape differ only in their secrets, so they cannot
// be told apart. A secret must never move to the other one.
func TestCompositeMonitorMaskedWebhookSameShapeIsNotRestored(t *testing.T) {
	prior := append(webhookActions("https://hooks.example.com/a", "", "{}", ""), webhookActions("https://hooks.example.com/b", "", "{}", "")...)
	for _, h := range []string{"headers"} {
		for _, a := range prior {
			a.(map[string]interface{})["action"].([]interface{})[0].(map[string]interface{})["webhook"].([]interface{})[0].(map[string]interface{})[h] = []interface{}{}
		}
	}
	for name, n := range map[string]int{"both present": 2, "one deleted": 1} {
		data := readMaskedCompositeActions(t, prior, n)
		for i := 0; i < n; i++ {
			if got := data.Get("actions." + strconv.Itoa(i) + ".action.0.webhook.0.url"); got != "" {
				t.Errorf("%s: actions.%d url = %#v, want empty", name, i, got)
			}
		}
	}
	// A single webhook with a single prior one is unambiguous.
	data := readMaskedCompositeActions(t, prior[:1], 1)
	if got := data.Get("actions.0.action.0.webhook.0.url"); got != "https://hooks.example.com/a" {
		t.Errorf("single webhook url = %#v, want the configured url", got)
	}
}

// After an out-of-band reorder each webhook still gets its own secrets when
// the non-secret fields tell them apart.
func TestCompositeMonitorMaskedWebhookFollowsReorder(t *testing.T) {
	a := webhookActions("https://hooks.example.com/a", "key-a", "{}", "")
	b := webhookActions("https://hooks.example.com/b", "key-b", "{}", "")
	b[0].(map[string]interface{})["action"].([]interface{})[0].(map[string]interface{})["webhook"].([]interface{})[0].(map[string]interface{})["method"] = "put"
	prior := append(a, b...)
	var m rest.CompositeMonitorResource
	raw := `{"id":"1","label":"m","condition":"A","constituents":[],"actions":[` +
		`{"action":{"id":"1","record":{"type":"Webhook","inline":true,"webhook":{"url":"` + maskedSecretPlaceholder + `","method":"Put","headers":[{"header":"X-Key","value":"` + maskedSecretPlaceholder + `"},{"header":"X-Plain","value":"plain"}],"body":"{}"}}},"levels":[]},` +
		`{"action":{"id":"2","record":{"type":"Webhook","inline":true,"webhook":{"url":"` + maskedSecretPlaceholder + `","method":"Post","headers":[{"header":"X-Key","value":"` + maskedSecretPlaceholder + `"},{"header":"X-Plain","value":"plain"}],"body":"{}"}}},"levels":[]}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	data := schema.TestResourceDataRaw(t, resourceCompositeMonitor().Schema, map[string]interface{}{"actions": prior})
	if diags := compositeMonitorToResourceData(&m, data); diags.HasError() {
		t.Fatal(diags)
	}
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url":             "https://hooks.example.com/b",
		"actions.0.action.0.webhook.0.headers.0.value": "key-b",
		"actions.1.action.0.webhook.0.url":             "https://hooks.example.com/a",
		"actions.1.action.0.webhook.0.headers.0.value": "key-a",
	} {
		if got := data.Get(key); got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}

func TestMonitorV2FlattenWebhookActionKeepsMaskedHeader(t *testing.T) {
	gqlWebhook := gql.MonitorV2WebhookAction{
		Url:    "https://hooks.example.com",
		Method: gql.MonitorV2HttpTypePost,
		Headers: []gql.MonitorV2WebhookHeader{
			{Header: "X-Key", Value: maskedSecretPlaceholder},
			{Header: "X-Plain", Value: "plain"},
		},
	}
	prior := []interface{}{map[string]interface{}{"headers": []interface{}{
		map[string]interface{}{"header": "X-Key", "value": "key-123"},
		map[string]interface{}{"header": "X-Plain", "value": "plain"},
	}}}
	value := func(flat []interface{}, i int) string {
		headers := flat[0].(map[string]interface{})["headers"].([]interface{})
		return headers[i].(map[string]interface{})["value"].(string)
	}
	if got := value(monitorV2FlattenWebhookAction(gqlWebhook, prior), 0); got != "key-123" {
		t.Errorf("with prior: got %q, want the configured value", got)
	}
	if got := value(monitorV2FlattenWebhookAction(gqlWebhook, nil), 0); got != "" {
		t.Errorf("without prior: got %q, want empty", got)
	}
}

// Webhooks of the same shape that differ in their levels are told apart, so
// each keeps its own secrets.
func TestCompositeMonitorMaskedWebhookSeparatedByLevels(t *testing.T) {
	a := webhookActions("https://hooks.example.com/critical", "key-a", "{}", "")
	b := webhookActions("https://hooks.example.com/warning", "key-b", "{}", "")
	a[0].(map[string]interface{})["levels"] = []interface{}{"critical"}
	b[0].(map[string]interface{})["levels"] = []interface{}{"warning"}
	raw := func(id, level string) string {
		return `{"action":{"id":"` + id + `","record":{"type":"Webhook","inline":true,"webhook":{"url":"` + maskedSecretPlaceholder + `","method":"Post","headers":[{"header":"X-Key","value":"` + maskedSecretPlaceholder + `"},{"header":"X-Plain","value":"plain"}],"body":"{}"}}},"levels":["` + level + `"],"sendEndNotifications":false}`
	}
	var m rest.CompositeMonitorResource
	if err := json.Unmarshal([]byte(`{"id":"1","label":"m","condition":"A","constituents":[],"actions":[`+raw("1", "Warning")+`,`+raw("2", "Critical")+`]}`), &m); err != nil {
		t.Fatal(err)
	}
	data := schema.TestResourceDataRaw(t, resourceCompositeMonitor().Schema, map[string]interface{}{"actions": append(a, b...)})
	if diags := compositeMonitorToResourceData(&m, data); diags.HasError() {
		t.Fatal(diags)
	}
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url": "https://hooks.example.com/warning",
		"actions.1.action.0.webhook.0.url": "https://hooks.example.com/critical",
	} {
		if got := data.Get(key); got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}

// readTwoSameShapeWebhooks reads two inline webhooks that differ only in their
// secrets. ids are the API ids in API order, prior holds the urls in state or
// config order, priorIDs their stored inline_action_id.
func readTwoSameShapeWebhooks(t *testing.T, ids [2]string, priorURLs, priorIDs [2]string, afterApply bool) *schema.ResourceData {
	t.Helper()
	var actions []string
	for _, id := range ids {
		actions = append(actions, `{"action":{"id":"`+id+`","record":{"type":"Webhook","inline":true,"webhook":{"url":"`+maskedSecretPlaceholder+
			`","method":"Post","headers":[],"body":"{}"}}},"levels":[],"sendEndNotifications":false}`)
	}
	var m rest.CompositeMonitorResource
	if err := json.Unmarshal([]byte(`{"id":"1","label":"m","condition":"A","constituents":[],"actions":[`+strings.Join(actions, ",")+`]}`), &m); err != nil {
		t.Fatal(err)
	}
	var prior []interface{}
	for i, url := range priorURLs {
		rule := webhookActions(url, "", "{}", "")[0].(map[string]interface{})
		rule["action"].([]interface{})[0].(map[string]interface{})["webhook"].([]interface{})[0].(map[string]interface{})["headers"] = []interface{}{}
		rule["inline_action_id"] = priorIDs[i]
		prior = append(prior, rule)
	}
	data := schema.TestResourceDataRaw(t, resourceCompositeMonitor().Schema, map[string]interface{}{"actions": prior})
	if diags := compositeMonitorSetResourceData(&m, data, afterApply); diags.HasError() {
		t.Fatal(diags)
	}
	return data
}

func requireWebhookURLs(t *testing.T, data *schema.ResourceData, want [2]string) {
	t.Helper()
	for i, url := range want {
		if got := data.Get("actions." + strconv.Itoa(i) + ".action.0.webhook.0.url"); got != url {
			t.Errorf("actions.%d url = %#v, want %#v", i, got, url)
		}
	}
}

// After an apply the webhooks come back in the order they were sent, so
// webhooks that differ only in their secrets keep them, and get their ids.
func TestCompositeMonitorSameShapeWebhooksSettleAfterApply(t *testing.T) {
	urls := [2]string{"https://hooks.example.com/a", "https://hooks.example.com/b"}
	data := readTwoSameShapeWebhooks(t, [2]string{"11", "12"}, urls, [2]string{"", ""}, true)
	requireWebhookURLs(t, data, urls)
	for i, id := range []string{"11", "12"} {
		if got := data.Get("actions." + strconv.Itoa(i) + ".inline_action_id"); got != id {
			t.Errorf("actions.%d inline_action_id = %#v, want %q", i, got, id)
		}
	}
}

// The ids in the prior actions belong to the actions that were replaced, so
// they must not be used to pair the new ones after an apply.
func TestCompositeMonitorApplyIgnoresStoredIDs(t *testing.T) {
	urls := [2]string{"https://hooks.example.com/b", "https://hooks.example.com/a"}
	data := readTwoSameShapeWebhooks(t, [2]string{"21", "22"}, urls, [2]string{"22", "21"}, true)
	requireWebhookURLs(t, data, urls)
}

// On a refresh the stored ids pair the webhooks, even when the API returns
// them in another order and they cannot be told apart otherwise.
func TestCompositeMonitorRefreshPairsSameShapeWebhooksByID(t *testing.T) {
	urls := [2]string{"https://hooks.example.com/a", "https://hooks.example.com/b"}
	data := readTwoSameShapeWebhooks(t, [2]string{"12", "11"}, urls, [2]string{"11", "12"}, false)
	requireWebhookURLs(t, data, [2]string{urls[1], urls[0]})
}

// An id that is unknown, missing or stored twice restores nothing.
func TestCompositeMonitorRefreshWithoutMatchingIDRestoresNothing(t *testing.T) {
	urls := [2]string{"https://hooks.example.com/a", "https://hooks.example.com/b"}
	for name, priorIDs := range map[string][2]string{
		"unknown ids": {"91", "92"},
		"no ids":      {"", ""},
		"duplicate":   {"11", "11"},
	} {
		data := readTwoSameShapeWebhooks(t, [2]string{"11", "12"}, urls, priorIDs, false)
		for i := 0; i < 2; i++ {
			if got := data.Get("actions." + strconv.Itoa(i) + ".action.0.webhook.0.url"); got != "" {
				t.Errorf("%s: actions.%d url = %#v, want empty", name, i, got)
			}
		}
	}
}

func monitorV2TestWebhookRule(url, method string) (gql.MonitorV2ActionRule, *gql.MonitorV2Action) {
	inline := true
	return gql.MonitorV2ActionRule{Definition: gql.MonitorV2ActionDefinition{Inline: &inline}, Levels: []gql.MonitorV2AlarmLevel{gql.MonitorV2AlarmLevelCritical}},
		&gql.MonitorV2Action{Inline: &inline, Type: gql.MonitorV2ActionTypeWebhook, Webhook: &gql.MonitorV2WebhookAction{
			Url: url, Method: gql.MonitorV2HttpType(method),
			Headers: []gql.MonitorV2WebhookHeader{{Header: "X-Key", Value: maskedSecretPlaceholder}},
		}}
}

func monitorV2TestPriorWebhook(url, method, key string) interface{} {
	return map[string]interface{}{
		"levels": []interface{}{"critical"},
		"action": []interface{}{map[string]interface{}{"webhook": []interface{}{map[string]interface{}{
			"url": url, "method": method,
			"headers": []interface{}{map[string]interface{}{"header": "X-Key", "value": key}},
		}}}},
	}
}

// Inline webhooks of observe_monitor_v2 keep their redacted header values,
// unless the pairing is ambiguous.
func TestMonitorV2InlineWebhookKeepsMaskedHeader(t *testing.T) {
	ruleA, actionA := monitorV2TestWebhookRule("https://hooks.example.com/a", "Post")
	ruleB, actionB := monitorV2TestWebhookRule("https://hooks.example.com/b", "Post")
	rules := []gql.MonitorV2ActionRule{ruleA, ruleB}
	actions := []*gql.MonitorV2Action{actionA, actionB}
	value := func(paired map[int][]interface{}, i int) string {
		flat := monitorV2FlattenActionRule(rules[i], actions[i], paired[i]).(map[string]interface{})
		webhook := flat["action"].([]any)[0].(map[string]any)["webhook"].([]interface{})[0].(map[string]interface{})
		return webhook["headers"].([]interface{})[0].(map[string]interface{})["value"].(string)
	}

	prior := []interface{}{
		monitorV2TestPriorWebhook("https://hooks.example.com/b", "post", "key-b"),
		monitorV2TestPriorWebhook("https://hooks.example.com/a", "post", "key-a"),
	}
	paired := monitorV2PairPriorWebhooks(rules, actions, prior)
	if got := value(paired, 0); got != "key-a" {
		t.Errorf("first webhook header = %q, want key-a", got)
	}
	if got := value(paired, 1); got != "key-b" {
		t.Errorf("second webhook header = %q, want key-b", got)
	}

	// The same url twice cannot be told apart: nothing is restored.
	same := []interface{}{
		monitorV2TestPriorWebhook("https://hooks.example.com/a", "post", "key-1"),
		monitorV2TestPriorWebhook("https://hooks.example.com/a", "post", "key-2"),
	}
	actions[1].Webhook.Url = "https://hooks.example.com/a"
	paired = monitorV2PairPriorWebhooks(rules, actions, same)
	for i := range rules {
		if got := value(paired, i); got != "" {
			t.Errorf("ambiguous webhook %d header = %q, want empty", i, got)
		}
	}

	// No prior (import) leaves it empty.
	if got := value(monitorV2PairPriorWebhooks(rules, actions, nil), 0); got != "" {
		t.Errorf("without prior: header = %q, want empty", got)
	}
}

// After an apply a webhook is paired by position only when its non-secret
// fields agree with the one at that position. When the response order differs
// from the request, secrets follow the non-secret fields or are not restored.
func TestCompositeMonitorApplyPairingChecksNonSecretFields(t *testing.T) {
	a := webhookActions("https://hooks.example.com/a", "key-a", "{}", "")
	b := webhookActions("https://hooks.example.com/b", "key-b", "{}", "")
	b[0].(map[string]interface{})["action"].([]interface{})[0].(map[string]interface{})["webhook"].([]interface{})[0].(map[string]interface{})["method"] = "put"
	prior := append(a, b...)

	read := func(prior []interface{}, methods ...string) *schema.ResourceData {
		var actions []string
		for i, method := range methods {
			actions = append(actions, `{"action":{"id":"`+strconv.Itoa(i+1)+`","record":{"type":"Webhook","inline":true,"webhook":{"url":"`+maskedSecretPlaceholder+`","method":"`+method+
				`","headers":[{"header":"X-Key","value":"`+maskedSecretPlaceholder+`"},{"header":"X-Plain","value":"plain"}],"body":"{}"}}},"levels":[]}`)
		}
		var m rest.CompositeMonitorResource
		if err := json.Unmarshal([]byte(`{"id":"1","label":"m","condition":"A","constituents":[],"actions":[`+strings.Join(actions, ",")+`]}`), &m); err != nil {
			t.Fatal(err)
		}
		data := schema.TestResourceDataRaw(t, resourceCompositeMonitor().Schema, map[string]interface{}{"actions": prior})
		if diags := compositeMonitorSetResourceData(&m, data, true); diags.HasError() {
			t.Fatal(diags)
		}
		return data
	}

	// Response in the order sent.
	data := read(prior, "Post", "Put")
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url": "https://hooks.example.com/a",
		"actions.1.action.0.webhook.0.url": "https://hooks.example.com/b",
	} {
		if got := data.Get(key); got != want {
			t.Errorf("in order: %s = %#v, want %#v", key, got, want)
		}
	}

	// Response in another order: the methods tell the webhooks apart.
	data = read(prior, "Put", "Post")
	for key, want := range map[string]string{
		"actions.0.action.0.webhook.0.url":             "https://hooks.example.com/b",
		"actions.0.action.0.webhook.0.headers.0.value": "key-b",
		"actions.1.action.0.webhook.0.url":             "https://hooks.example.com/a",
		"actions.1.action.0.webhook.0.headers.0.value": "key-a",
	} {
		if got := data.Get(key); got != want {
			t.Errorf("reordered: %s = %#v, want %#v", key, got, want)
		}
	}

	// A response that agrees with nothing sent restores nothing.
	data = read(prior, "Delete", "Patch")
	for i := 0; i < 2; i++ {
		if got := data.Get("actions." + strconv.Itoa(i) + ".action.0.webhook.0.url"); got != "" {
			t.Errorf("mismatch: actions.%d url = %#v, want empty", i, got)
		}
	}
}
