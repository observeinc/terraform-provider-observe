package observe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	observeclient "github.com/observeinc/terraform-provider-observe/client"
	"github.com/observeinc/terraform-provider-observe/client/rest"
)

type defaultIngestRouteRequest struct {
	method string
	path   string
	body   map[string]interface{}
}

// defaultIngestRouteServer records each request and answers it with the next response listed
// for its method, repeating the last one.
func defaultIngestRouteServer(t *testing.T, responses map[string][]string) (*httptest.Server, *[]defaultIngestRouteRequest) {
	t.Helper()
	requests := []defaultIngestRouteRequest{}
	answered := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]interface{}
		if request.Method != http.MethodGet {
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Errorf("decode request body: %v", err)
			}
		}
		requests = append(requests, defaultIngestRouteRequest{method: request.Method, path: request.URL.Path, body: body})
		methodResponses, ok := responses[request.Method]
		if !ok {
			t.Errorf("unexpected method %s", request.Method)
			writer.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		response := methodResponses[min(answered[request.Method], len(methodResponses)-1)]
		answered[request.Method]++
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodPost {
			writer.WriteHeader(http.StatusCreated)
		}
		_, _ = writer.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func requestMethods(requests []defaultIngestRouteRequest) []string {
	methods := make([]string, 0, len(requests))
	for _, request := range requests {
		methods = append(methods, request.method)
	}
	return methods
}

func TestResourceDefaultIngestRouteCreateUpdatesExistingDefaultRoute(t *testing.T) {
	server, requests := defaultIngestRouteServer(t, map[string][]string{
		http.MethodGet:   {`{"ingestRoutes":[{"id":"41030001","pipeline":"filter true","destinationId":"41007777"},{"id":"41030002","pipeline":"","destinationId":"41009999"}]}`},
		http.MethodPatch: {`{"id":"41030002","pipeline":"","destinationId":"41009999"}`},
	})
	data := schema.TestResourceDataRaw(t, resourceDefaultIngestRoute().Schema, map[string]interface{}{
		"type":           "any",
		"destination_id": "41009999",
	})
	client := &observeclient.Client{Rest: rest.New(server.URL, server.Client())}
	if diags := resourceDefaultIngestRouteCreate(context.Background(), data, client); diags.HasError() {
		t.Fatalf("create default ingest route: %v", diags)
	}
	if got, want := requestMethods(*requests), []string{http.MethodGet, http.MethodPatch, http.MethodGet}; !reflect.DeepEqual(got, want) {
		t.Fatalf("request sequence = %v, want %v", got, want)
	}
	patch := (*requests)[1]
	if got, want := patch.path, "/v1/ingest/routes/any/41030002"; got != want {
		t.Errorf("PATCH path = %q, want %q", got, want)
	}
	if got, want := patch.body["destinationId"], "41009999"; got != want {
		t.Errorf("destinationId = %#v, want %q", got, want)
	}
	if value, ok := patch.body["secondaryDestinationId"]; !ok || value != nil {
		t.Errorf("secondaryDestinationId = %#v, want explicit null", patch.body["secondaryDestinationId"])
	}
	for _, key := range []string{"pipeline", "enabled"} {
		if _, ok := patch.body[key]; ok {
			t.Errorf("update request must not contain %s: %#v", key, patch.body)
		}
	}
	if data.Id() != "any" {
		t.Errorf("state ID = %q, want %q", data.Id(), "any")
	}
	if data.Get("route_id") != "41030002" {
		t.Errorf("route_id = %q, want default route ID", data.Get("route_id"))
	}
}

func TestResourceDefaultIngestRouteCreateCreatesMissingDefaultRoute(t *testing.T) {
	server, requests := defaultIngestRouteServer(t, map[string][]string{
		http.MethodGet: {
			`{"ingestRoutes":[]}`,
			`{"ingestRoutes":[{"id":"41030003","pipeline":"","destinationId":"41007777","secondaryDestinationId":"41008888"}]}`,
		},
		http.MethodPost:  {`{"id":"41030003","pipeline":"","destinationId":"41007777"}`},
		http.MethodPatch: {`{"id":"41030003","pipeline":"","destinationId":"41007777","secondaryDestinationId":"41008888"}`},
	})
	data := schema.TestResourceDataRaw(t, resourceDefaultIngestRoute().Schema, map[string]interface{}{
		"type":                     "k8sentity",
		"destination_id":           "41007777",
		"secondary_destination_id": "41008888",
	})
	client := &observeclient.Client{Rest: rest.New(server.URL, server.Client())}
	if diags := resourceDefaultIngestRouteCreate(context.Background(), data, client); diags.HasError() {
		t.Fatalf("create default ingest route: %v", diags)
	}
	if got, want := requestMethods(*requests), []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodGet}; !reflect.DeepEqual(got, want) {
		t.Fatalf("request sequence = %v, want %v", got, want)
	}
	create := (*requests)[1].body
	if value, ok := create["pipeline"]; !ok || value != "" {
		t.Errorf("create pipeline = %#v, want empty string", create["pipeline"])
	}
	if got, want := create["destinationId"], "41007777"; got != want {
		t.Errorf("create destinationId = %#v, want %q", got, want)
	}
	if got, want := (*requests)[2].body["secondaryDestinationId"], "41008888"; got != want {
		t.Errorf("update secondaryDestinationId = %#v, want %q", got, want)
	}
	if data.Get("route_id") != "41030003" || data.Get("secondary_destination_id") != "41008888" {
		t.Errorf("state = route_id %q, secondary_destination_id %q", data.Get("route_id"), data.Get("secondary_destination_id"))
	}
}

func TestResourceDefaultIngestRouteReadIgnoresNonDefaultRoutes(t *testing.T) {
	server, _ := defaultIngestRouteServer(t, map[string][]string{
		http.MethodGet: {`{"ingestRoutes":[{"id":"41030001","pipeline":"filter true","destinationId":"41007777","secondaryDestinationId":"41008888"},{"id":"41030002","pipeline":"","destinationId":"41009999"}]}`},
	})
	data := schema.TestResourceDataRaw(t, resourceDefaultIngestRoute().Schema, map[string]interface{}{
		"type":                     "otellogs",
		"destination_id":           "41007777",
		"secondary_destination_id": "41008888",
	})
	data.SetId("otellogs")
	client := &observeclient.Client{Rest: rest.New(server.URL, server.Client())}
	if diags := resourceDefaultIngestRouteRead(context.Background(), data, client); diags.HasError() {
		t.Fatalf("read default ingest route: %v", diags)
	}
	if data.Get("route_id") != "41030002" || data.Get("destination_id") != "41009999" || data.Get("secondary_destination_id") != "" {
		t.Errorf("state = route_id %q, destination_id %q, secondary_destination_id %q",
			data.Get("route_id"), data.Get("destination_id"), data.Get("secondary_destination_id"))
	}
}

func TestResourceDefaultIngestRouteReadClearsStateWithoutDefaultRoute(t *testing.T) {
	server, _ := defaultIngestRouteServer(t, map[string][]string{
		http.MethodGet: {`{"ingestRoutes":[{"id":"41030001","pipeline":"filter true","destinationId":"41007777"}]}`},
	})
	data := schema.TestResourceDataRaw(t, resourceDefaultIngestRoute().Schema, map[string]interface{}{
		"type":           "otellogs",
		"destination_id": "41007777",
	})
	data.SetId("otellogs")
	client := &observeclient.Client{Rest: rest.New(server.URL, server.Client())}
	if diags := resourceDefaultIngestRouteRead(context.Background(), data, client); diags.HasError() {
		t.Fatalf("read default ingest route: %v", diags)
	}
	if data.Id() != "" {
		t.Errorf("state ID = %q, want cleared", data.Id())
	}
}

func TestResourceDefaultIngestRouteDeleteSendsNoRequest(t *testing.T) {
	server, requests := defaultIngestRouteServer(t, map[string][]string{})
	data := schema.TestResourceDataRaw(t, resourceDefaultIngestRoute().Schema, map[string]interface{}{
		"type":           "any",
		"destination_id": "41007777",
	})
	data.SetId("any")
	client := &observeclient.Client{Rest: rest.New(server.URL, server.Client())}
	if diags := resourceDefaultIngestRouteDelete(context.Background(), data, client); diags.HasError() {
		t.Fatalf("delete default ingest route: %v", diags)
	}
	if len(*requests) != 0 {
		t.Errorf("requests = %v, want none", requestMethods(*requests))
	}
	if data.Id() != "" {
		t.Errorf("state ID = %q, want cleared", data.Id())
	}
}
