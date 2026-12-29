package observe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	observeclient "github.com/observeinc/terraform-provider-observe/client"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
	"github.com/observeinc/terraform-provider-observe/client/rest"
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
		"another method": {map[string]interface{}{
			"url": url, "method": "put", "body": "{}",
			"headers": []interface{}{map[string]interface{}{"header": "Authorization", "value": "Bearer t"}},
		}, redactedValue},
	} {
		t.Run(name, func(t *testing.T) {
			raw := map[string]interface{}{}
			if tt.prior != nil {
				raw["webhook"] = []interface{}{tt.prior}
			}
			data := schema.TestResourceDataRaw(t, resourceMonitorV2Action().Schema, raw)
			action := &gql.MonitorV2Action{Id: "1", Type: gql.MonitorV2ActionTypeWebhook, Webhook: webhookWithMaskedHeaders()}
			if diags := monitorV2ActionToResourceData(action, data, true); diags.HasError() {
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

// Two headers of one name each keep their own value.
func TestKeepMaskedWebhookHeadersByPosition(t *testing.T) {
	data := schema.TestResourceDataRaw(t, resourceMonitorV2Action().Schema, map[string]interface{}{
		"webhook": []interface{}{priorWebhook("https://example.com/hook", "X-Key", "one", "X-Key", "two")},
	})
	w := webhookWithMaskedHeaders()
	redact := true
	w.Headers = []gql.MonitorV2WebhookHeader{
		{Header: "X-Key", Value: redactedValue, Redact: &redact},
		{Header: "X-Key", Value: redactedValue, Redact: &redact},
	}
	keepMaskedWebhookHeaders(w, data, "webhook.0.")
	if w.Headers[0].Value != "one" || w.Headers[1].Value != "two" {
		t.Errorf("values = %q, %q", w.Headers[0].Value, w.Headers[1].Value)
	}
}

// inlineActionServer answers getMonitorV2Action with a redacted header, or with
// an error when fail is set.
func inlineActionServer(t *testing.T, fail bool) *observeclient.Client {
	t.Helper()
	client, _ := gqlServer(t, func(string) string {
		if fail {
			return gqlUnavailable
		}
		return `{"data":{"monitorV2Action":{"id":"2","type":"Webhook","webhook":{
			"url":"https://example.com/hook","method":"Post","body":"{}",
			"headers":[{"header":"Authorization","value":"***REDACTED***","redact":true}]}}}}`
	})
	return client
}

func TestMonitorV2ReadInlineAction(t *testing.T) {
	inline := true
	rules := []gql.MonitorV2ActionRule{{ActionID: "1"}, {ActionID: "2"}}
	rules[1].Definition.Inline = &inline
	data := schema.TestResourceDataRaw(t, resourceMonitorV2().Schema, map[string]interface{}{
		"actions": []interface{}{
			map[string]interface{}{"oid": "o:::monitorv2action:1"},
			inlineRule("https://example.com/hook", true, "Authorization"),
		},
	})

	got, err := monitorV2FlattenActionRules(context.Background(), inlineActionServer(t, false), data, rules, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := data.Set("actions", got); err != nil {
		t.Fatal(err)
	}
	if value := data.Get("actions.1.action.0.webhook.0.headers.0.value"); value != "Bearer t" {
		t.Errorf("value = %q", value)
	}

	if _, err := monitorV2FlattenActionRules(context.Background(), inlineActionServer(t, true), data, rules, true); err == nil {
		t.Error("want an error when the inline action cannot be read")
	}
}

// gqlServer answers each GraphQL operation with respond and records the
// requests.
func gqlServer(t *testing.T, respond func(operation string) string) (*observeclient.Client, *[]string) {
	t.Helper()
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, string(body))
		var req struct {
			OperationName string `json:"operationName"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		response := respond(req.OperationName)
		if response == gqlUnavailable {
			w.WriteHeader(http.StatusInternalServerError)
		}
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	m, err := gql.New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return &observeclient.Client{Config: &observeclient.Config{}, Meta: m, Rest: rest.New(server.URL, server.Client())}, &requests
}

const gqlUnavailable = `{"data":null,"errors":[{"message":"unavailable"}]}`

// A failed update must not leave the unsaved header value in state.
func TestFailedUpdateKeepsState(t *testing.T) {
	const url = "https://example.com/hook"
	rule := func(value string) interface{} {
		r := inlineRule(url, true, "Authorization")
		action := r.(map[string]interface{})["action"].([]interface{})[0].(map[string]interface{})
		webhook := action["webhook"].([]interface{})[0].(map[string]interface{})
		webhook["headers"].([]interface{})[0].(map[string]interface{})["value"] = value
		return r
	}
	monitor := func(value string) map[string]interface{} {
		return map[string]interface{}{"workspace": "o:::workspace:1", "name": "a", "actions": []interface{}{rule(value)}}
	}
	for name, tt := range map[string]struct {
		res    *schema.Resource
		config func(string) map[string]interface{}
		path   string
	}{
		"monitor_v2_action": {resourceMonitorV2Action(), func(value string) map[string]interface{} {
			return map[string]interface{}{"name": "a", "type": "webhook",
				"webhook": []interface{}{priorWebhook(url, "Authorization", value)}}
		}, "webhook.0.headers.0.value"},
		"monitor_v2": {resourceMonitorV2(), func(value string) map[string]interface{} {
			config := monitor(value)
			config["rule_kind"] = "count"
			config["inputs"] = map[string]interface{}{"test": "o:::dataset:1"}
			config["stage"] = []interface{}{map[string]interface{}{"pipeline": "filter true"}}
			return config
		}, "actions.0.action.0.webhook.0.headers.0.value"},
		"composite_monitor": {resourceCompositeMonitor(), monitor, "actions.0.action.0.webhook.0.headers.0.value"},
	} {
		t.Run(name, func(t *testing.T) {
			client, requests := gqlServer(t, func(operation string) string {
				if operation == "listWorkspaces" {
					return `{"data":{"workspaces":[{"id":"1","label":"d"}]}}`
				}
				return gqlUnavailable
			})
			data := updateData(t, tt.res, tt.config("old"), tt.config("new"))
			diags := tt.res.UpdateContext(context.Background(), data, client)
			if !diags.HasError() {
				t.Fatal("want an error")
			}
			if !slices.ContainsFunc(*requests, func(r string) bool { return strings.Contains(r, `"new"`) }) {
				t.Fatalf("the write was not attempted: %v", *requests)
			}
			if got := data.State().Attributes[tt.path]; got != "old" {
				t.Errorf("value in state = %q, want old", got)
			}
		})
	}
}

// A shared action recreated after it was deleted keeps redact.
func TestMonitorV2ActionRecreateKeepsRedact(t *testing.T) {
	config := func(name string, redact interface{}) map[string]interface{} {
		webhook := priorWebhook("https://example.com/hook", "Authorization", "t")
		if redact != nil {
			webhook["headers"].([]interface{})[0].(map[string]interface{})["redact"] = redact
		}
		return map[string]interface{}{"workspace": "o:::workspace:1", "name": name, "type": "webhook",
			"webhook": []interface{}{webhook}}
	}
	res := resourceMonitorV2Action()
	data := updateData(t, res, config("a", true), config("b", nil))
	client, requests := gqlServer(t, func(operation string) string {
		switch operation {
		case "listWorkspaces":
			return `{"data":{"workspaces":[{"id":"1","label":"d"}]}}`
		case "updateMonitorV2Action":
			return `{"data":null,"errors":[{"message":"gone","extensions":{"code":"NOT_FOUND"}}]}`
		default:
			return `{"data":{"monitorV2Action":{"id":"9","name":"b","type":"Webhook"}}}`
		}
	})
	if diags := res.UpdateContext(context.Background(), data, client); diags.HasError() {
		t.Fatal(diags)
	}
	if !slices.ContainsFunc(*requests, func(r string) bool {
		return strings.Contains(r, "createMonitorV2Action") && strings.Contains(r, `"redact":true`)
	}) {
		t.Fatalf("create request: %v", *requests)
	}
	if got := data.State().Attributes["name"]; got != "b" || data.Id() != "9" {
		t.Errorf("state: name = %q, id = %q", got, data.Id())
	}
}

func TestMonitorV2ReadDeletedInlineAction(t *testing.T) {
	inline := true
	rules := []gql.MonitorV2ActionRule{{ActionID: "2"}}
	rules[0].Definition.Inline = &inline
	data := schema.TestResourceDataRaw(t, resourceMonitorV2().Schema, map[string]interface{}{
		"actions": []interface{}{inlineRule("https://example.com/hook", true, "Authorization")},
	})
	client, _ := gqlServer(t, func(string) string {
		return `{"data":null,"errors":[{"message":"gone","extensions":{"code":"NOT_FOUND"}}]}`
	})
	got, err := monitorV2FlattenActionRules(context.Background(), client, data, rules, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := data.Set("actions", got); err != nil {
		t.Fatal(err)
	}
	if url := data.Get("actions.0.action.0.webhook.0.url"); url != "" {
		t.Errorf("url = %q, want blank", url)
	}
	if redact := data.Get("actions.0.action.0.webhook.0.headers.0.redact"); redact != true {
		t.Errorf("redact = %v, want true", redact)
	}
}

// rawRedact is a raw config that sets redact on the first header of the first
// inline action.
func rawRedact(redact bool) cty.Value {
	list := func(key string, v cty.Value) cty.Value {
		return cty.ObjectVal(map[string]cty.Value{key: cty.ListVal([]cty.Value{v})})
	}
	header := cty.ObjectVal(map[string]cty.Value{"redact": cty.BoolVal(redact)})
	return list("actions", list("action", list("webhook", list("headers", header))))
}

// An explicit redact = false wins over prior state on an inline action.
func TestInlineWebhookExplicitFalseWins(t *testing.T) {
	const url = "https://example.com/a"
	for name, resource := range inlineResources() {
		res := resource.res
		t.Run(name, func(t *testing.T) {
			prior := schema.TestResourceDataRaw(t, res.Schema, map[string]interface{}{
				"actions": []interface{}{inlineRule(url, true, "Authorization")},
			})
			prior.SetId("1")
			sm := schema.InternalMap(res.Schema)
			diff, err := sm.Diff(context.Background(), prior.State(), terraform.NewResourceConfigRaw(map[string]interface{}{
				"actions": []interface{}{inlineRule(url, false, "Authorization")},
			}), nil, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			diff.RawConfig = rawRedact(false)
			data, err := sm.Data(prior.State(), diff)
			if err != nil {
				t.Fatal(err)
			}
			if r := resource.redacts(t, data)[0]; r == nil || *r {
				t.Errorf("redact = %v, want false", r)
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

// updateData returns the data of an update from the old config to the new one.
func updateData(t *testing.T, res *schema.Resource, old, updated map[string]interface{}) *schema.ResourceData {
	t.Helper()
	prior := schema.TestResourceDataRaw(t, res.Schema, old)
	prior.SetId("1")
	sm := schema.InternalMap(res.Schema)
	diff, err := sm.Diff(context.Background(), prior.State(), terraform.NewResourceConfigRaw(updated), nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	data, err := sm.Data(prior.State(), diff)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func inlineRule(url string, redact interface{}, header string) interface{} {
	h := map[string]interface{}{"header": header, "value": "Bearer t"}
	if redact != nil {
		h["redact"] = redact
	}
	return map[string]interface{}{"action": []interface{}{map[string]interface{}{
		"type": "webhook",
		"webhook": []interface{}{map[string]interface{}{
			"url": url, "method": "post", "body": "{}", "headers": []interface{}{h},
		}},
	}}}
}

// inlineResource is a resource with inline actions and the redact of the first
// header of each action in its save request.
type inlineResource struct {
	res     *schema.Resource
	redacts func(*testing.T, *schema.ResourceData) []*bool
}

func inlineResources() map[string]inlineResource {
	return map[string]inlineResource{

		"monitor_v2": {resourceMonitorV2(), func(t *testing.T, data *schema.ResourceData) (got []*bool) {
			rules, diags := newMonitorV2ActionAndRelationInputs(data)
			if diags.HasError() {
				t.Fatal(diags)
			}
			for _, r := range rules {
				got = append(got, r.Action.Webhook.Headers[0].Redact)
			}
			return got
		}},
		"composite_monitor": {resourceCompositeMonitor(), func(t *testing.T, data *schema.ResourceData) (got []*bool) {
			rules, diags := newCompositeMonitorActionRuleInputs(data)
			if diags.HasError() {
				t.Fatal(diags)
			}
			for _, r := range rules {
				got = append(got, r.InlineAction.Webhook.Headers[0].Redact)
			}
			return got
		}},
	}
}

// An inline action is recreated on update, so an unset redact must carry over.
func TestInlineWebhookKeepsRedactOnUpdate(t *testing.T) {
	const a, b = "https://example.com/a", "https://example.com/b"
	cases := map[string]struct {
		old, updated []interface{}
		want         []string
	}{
		"unchanged": {
			[]interface{}{inlineRule(a, true, "Authorization")},
			[]interface{}{inlineRule(a, nil, "authorization")},
			[]string{"true"},
		},
		"reordered": {
			[]interface{}{inlineRule(a, true, "Authorization"), inlineRule(b, nil, "Authorization")},
			[]interface{}{inlineRule(b, nil, "Authorization"), inlineRule(a, nil, "Authorization")},
			[]string{"true", "true"},
		},
		"new url": {
			[]interface{}{inlineRule(a, true, "Authorization")},
			[]interface{}{inlineRule(b, nil, "Authorization")},
			[]string{"true"},
		},
		// The plan carries redact over by position, so no less may be sent.
		"renamed header": {
			[]interface{}{inlineRule(a, true, "Authorization")},
			[]interface{}{inlineRule(a, nil, "X-Api-Key")},
			[]string{"true"},
		},
		"never redacted": {
			[]interface{}{inlineRule(a, nil, "Authorization")},
			[]interface{}{inlineRule(a, nil, "Authorization")},
			[]string{"<nil>"},
		},
	}
	for resourceName, resource := range inlineResources() {
		for name, tt := range cases {
			t.Run(resourceName+"/"+name, func(t *testing.T) {
				data := updateData(t, resource.res,
					map[string]interface{}{"actions": tt.old},
					map[string]interface{}{"name": "renamed", "actions": tt.updated})
				var got []string
				for _, redact := range resource.redacts(t, data) {
					if redact == nil {
						got = append(got, "<nil>")
					} else {
						got = append(got, fmt.Sprint(*redact))
					}
				}
				if !slices.Equal(got, tt.want) {
					t.Errorf("redact = %v, want %v", got, tt.want)
				}
			})
		}
	}
}

// An error after the save would taint the new monitor for replacement.
func TestMonitorV2CreateWarnsOnInlineReadFailure(t *testing.T) {
	client, _ := gqlServer(t, func(operation string) string {
		switch operation {
		case "listWorkspaces":
			return `{"data":{"workspaces":[{"id":"1","label":"d"}]}}`
		case "getMonitorV2Action":
			return gqlUnavailable
		default:
			return `{"data":{"monitorV2":{"id":"5","workspaceId":"1","name":"a","ruleKind":"Count",
				"definition":{"lookbackTime":"600000000000"},"actionRules":[{"actionID":"2","definition":{"inline":true}}]}}}`
		}
	})
	res := resourceMonitorV2()
	data := schema.TestResourceDataRaw(t, res.Schema, map[string]interface{}{
		"name": "a", "rule_kind": "count",
		"inputs": map[string]interface{}{"test": "o:::dataset:1"},
		"stage":  []interface{}{map[string]interface{}{"pipeline": "filter true"}},
	})
	diags := res.CreateContext(context.Background(), data, client)
	if diags.HasError() || len(diags) == 0 || data.Id() != "5" {
		t.Errorf("diags = %v, id = %q, want a warning and the new id", diags, data.Id())
	}
}

// The API never returns a redacted value, so the plan after an import shows a
// diff. One apply sends the configured value, and the plan is then empty.
func TestMonitorV2ActionImportRedactedHeader(t *testing.T) {
	client, requests := gqlServer(t, func(operation string) string {
		if operation == "deleteMonitorV2Action" {
			return `{"data":{"resultStatus":{"success":true}}}`
		}
		return `{"data":{"monitorV2Action":{"id":"2","workspaceId":"1","name":"a","type":"Webhook",
			"createdBy":"3","createdDate":"2026-01-01T00:00:00Z","webhook":{
			"url":"https://example.com/hook","method":"Post","body":"{}",
			"headers":[{"header":"Authorization","value":"***REDACTED***","redact":true}]}}}}`
	})
	provider := Provider()
	provider.ConfigureContextFunc = func(context.Context, *schema.ResourceData) (interface{}, diag.Diagnostics) {
		return client, nil
	}
	config := `
provider "observe" {
  customer  = "1"
  domain    = "example.com"
  api_token = "x"
}
resource "observe_monitor_v2_action" "a" {
  workspace = "o:::workspace:1"
  name      = "a"
  type      = "webhook"
  webhook {
    url    = "https://example.com/hook"
    method = "post"
    body   = "{}"
    headers {
      header = "Authorization"
      value  = "Bearer t"
      redact = true
    }
  }
}`
	setFakeProviderEnv(t)
	resource.UnitTest(t, resource.TestCase{
		ProviderFactories: map[string]func() (*schema.Provider, error){
			"observe": func() (*schema.Provider, error) { return provider, nil },
		},
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "observe_monitor_v2_action.a",
				ImportState:        true,
				ImportStateId:      "2",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["webhook.0.headers.0.value"]; got != redactedValue {
						return fmt.Errorf("imported value = %q, want the mask", got)
					}
					return nil
				},
			},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: true},
			// The test framework fails the step if a plan after the apply is not empty.
			{Config: config},
		},
	})
	if !slices.ContainsFunc(*requests, func(r string) bool {
		return strings.Contains(r, "updateMonitorV2Action") && strings.Contains(r, `"value":"Bearer t"`)
	}) {
		t.Errorf("the configured value was not sent: %v", *requests)
	}
}

// The data sources have no redact attribute, so that exported HCL never pins it.
func TestMonitorV2DataSourcesOmitRedact(t *testing.T) {
	const action = `{"data":{"monitorV2Action":{"id":"2","workspaceId":"1","name":"a","type":"Webhook","webhook":{
		"url":"https://example.com/hook","method":"Post","body":"{}","headers":[
		{"header":"A","value":"***REDACTED***","redact":true},
		{"header":"B","value":"b","redact":false},
		{"header":"C","value":"c","redact":null}]}}}}`
	client, _ := gqlServer(t, func(operation string) string {
		if operation == "getMonitorV2Action" {
			return action
		}
		return `{"data":{"monitorV2":{"id":"5","workspaceId":"1","name":"a","ruleKind":"Count",
			"definition":{"lookbackTime":"600000000000"},"actionRules":[{"actionID":"2","definition":{"inline":true}}]}}}`
	})
	for name, tt := range map[string]struct {
		res    *schema.Resource
		id     string
		prefix string
	}{
		"monitor_v2_action": {dataSourceMonitorV2Action(), "2", "webhook.0."},
		"monitor_v2":        {dataSourceMonitorV2(), "5", "actions.0.action.0.webhook.0."},
	} {
		t.Run(name, func(t *testing.T) {
			data := schema.TestResourceDataRaw(t, tt.res.Schema, map[string]interface{}{"id": tt.id})
			if diags := tt.res.ReadContext(context.Background(), data, client); diags.HasError() {
				t.Fatal(diags)
			}
			attributes := data.State().Attributes
			for i, want := range []string{redactedValue, "b", "c"} {
				header := fmt.Sprintf("%sheaders.%d.", tt.prefix, i)
				if got := attributes[header+"value"]; got != want {
					t.Errorf("%svalue = %q, want %q", header, got, want)
				}
			}
			for key := range attributes {
				if strings.HasSuffix(key, ".redact") {
					t.Errorf("data source has %s", key)
				}
			}
		})
	}
}
