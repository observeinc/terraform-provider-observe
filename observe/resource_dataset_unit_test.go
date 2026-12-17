package observe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	observeclient "github.com/observeinc/terraform-provider-observe/client"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
)

// TestFlattenAndSetQueryStageInput tests that flattenAndSetQuery correctly
// preserves or omits the stage.input field across all cases: single-input first
// stage, aliased-chain stages (including the redundant-input perpetual-diff bug),
// and non-redundant explicit inputs. See TestAccObserveDatasetRedundantAliasInputNoPerpetualDiff
// for the end-to-end acceptance-test regression guard for the bug itself.
func TestFlattenAndSetQueryStageInput(t *testing.T) {
	const (
		wsOID  = "o:::workspace:41000215"
		ds1OID = "o:::dataset:41000001"
		ds2OID = "o:::dataset:41000002"
		ds1ID  = "41000001"
		ds2ID  = "41000002"
	)

	ptr := func(s string) *string { return &s }

	cases := []struct {
		name         string
		configInputs map[string]interface{}
		configStages []interface{}
		gqlStages    []gql.StageQuery
		outputStage  string
		wantInputs   []string // expected stage[i].input in state after flattenAndSetQuery
	}{
		{
			// Stage 0 with a single external input and no explicit input in
			// config. flattenQuery omits it (defaulted from the sole input);
			// the fallback reads config = "" → state stays "".
			name:         "stage0_single_input_no_config_input",
			configInputs: map[string]interface{}{"ds": ds1OID},
			configStages: []interface{}{
				map[string]interface{}{"pipeline": "filter true"},
			},
			gqlStages: []gql.StageQuery{
				{
					Id:       ptr("stage-0"),
					Pipeline: "filter true",
					Input: []gql.StageQueryInputInputDefinition{
						{InputName: "ds", DatasetId: ptr(ds1ID)},
					},
				},
			},
			outputStage: "stage-0",
			wantInputs:  []string{""},
		},
		{
			// Stage 0 with a single external input and an explicit input = "ds"
			// in config. flattenQuery omits it (defaulted), but the fallback
			// preserves the config value → state gets "ds".
			name:         "stage0_single_input_explicit_config_input",
			configInputs: map[string]interface{}{"ds": ds1OID},
			configStages: []interface{}{
				map[string]interface{}{"input": "ds", "pipeline": "filter true"},
			},
			gqlStages: []gql.StageQuery{
				{
					Id:       ptr("stage-0"),
					Pipeline: "filter true",
					Input: []gql.StageQueryInputInputDefinition{
						{InputName: "ds", DatasetId: ptr(ds1ID)},
					},
				},
			},
			outputStage: "stage-0",
			wantInputs:  []string{"ds"},
		},
		{
			// Stage 1 chains implicitly from aliased stage 0; config has no
			// explicit input on stage 1. flattenQuery omits it (alias chain);
			// fallback reads config = "" → state stays "".
			name:         "aliased_chain_no_config_input",
			configInputs: map[string]interface{}{"ds": ds1OID},
			configStages: []interface{}{
				map[string]interface{}{"alias": "base_stage", "pipeline": "filter true"},
				map[string]interface{}{"pipeline": "filter false"},
			},
			gqlStages: []gql.StageQuery{
				{
					Id:       ptr("stage-0"),
					Pipeline: "filter true",
					Input: []gql.StageQueryInputInputDefinition{
						{InputName: "ds", DatasetId: ptr(ds1ID)},
					},
				},
				{
					Id:       ptr("stage-1"),
					Pipeline: "filter false",
					Input: []gql.StageQueryInputInputDefinition{
						// InputName matches the alias; StageId ties it back to stage-0
						{InputName: "base_stage", StageId: ptr("stage-0")},
					},
				},
			},
			outputStage: "stage-1",
			wantInputs:  []string{"", ""},
		},
		{
			// THE BUG FIX: stage 1 chains from aliased stage 0 but config sets
			// input = "base_stage" explicitly (the redundant form). Before the
			// fix, flattenAndSetQuery cleared it → state got ""; after the fix,
			// the config value is preserved → state gets "base_stage".
			name:         "aliased_chain_explicit_redundant_config_input",
			configInputs: map[string]interface{}{"ds": ds1OID},
			configStages: []interface{}{
				map[string]interface{}{"alias": "base_stage", "pipeline": "filter true"},
				map[string]interface{}{"input": "base_stage", "pipeline": "filter false"},
			},
			gqlStages: []gql.StageQuery{
				{
					Id:       ptr("stage-0"),
					Pipeline: "filter true",
					Input: []gql.StageQueryInputInputDefinition{
						{InputName: "ds", DatasetId: ptr(ds1ID)},
					},
				},
				{
					Id:       ptr("stage-1"),
					Pipeline: "filter false",
					Input: []gql.StageQueryInputInputDefinition{
						{InputName: "base_stage", StageId: ptr("stage-0")},
					},
				},
			},
			outputStage: "stage-1",
			wantInputs:  []string{"", "base_stage"},
		},
		{
			// Stage 1 has a non-redundant explicit input pointing to a second
			// external dataset. flattenQuery's default branch sets Input, so the
			// fix's fallback path is never reached. No behavioral change expected.
			name:         "non_redundant_explicit_input_to_second_dataset",
			configInputs: map[string]interface{}{"ds1": ds1OID, "ds2": ds2OID},
			configStages: []interface{}{
				map[string]interface{}{"pipeline": "filter true"},
				map[string]interface{}{"input": "ds2", "pipeline": "filter false"},
			},
			gqlStages: []gql.StageQuery{
				{
					Id:       ptr("stage-0"),
					Pipeline: "filter true",
					Input: []gql.StageQueryInputInputDefinition{
						{InputName: "ds1", DatasetId: ptr(ds1ID)},
					},
				},
				{
					Id:       ptr("stage-1"),
					Pipeline: "filter false",
					Input: []gql.StageQueryInputInputDefinition{
						{InputName: "ds2", DatasetId: ptr(ds2ID)},
					},
				},
			},
			outputStage: "stage-1",
			wantInputs:  []string{"ds1", "ds2"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			raw := map[string]interface{}{
				"workspace": wsOID,
				"name":      "test-dataset",
				"inputs":    tc.configInputs,
				"stage":     tc.configStages,
			}
			d := schema.TestResourceDataRaw(t, resourceDataset().Schema, raw)

			if _, err := flattenAndSetQuery(d, tc.gqlStages, tc.outputStage, false); err != nil {
				t.Fatalf("flattenAndSetQuery error: %v", err)
			}

			stages := d.Get("stage").([]interface{})
			if len(stages) != len(tc.wantInputs) {
				t.Fatalf("got %d stages, want %d", len(stages), len(tc.wantInputs))
			}
			for i, want := range tc.wantInputs {
				s, ok := stages[i].(map[string]interface{})
				if !ok {
					t.Fatalf("stage[%d] is not a map", i)
				}
				got, _ := s["input"].(string)
				if got != want {
					t.Errorf("stage[%d].input = %q, want %q", i, got, want)
				}
			}
		})
	}
}

func TestFilterDematerializedDataset(t *testing.T) {
	current := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "41000001", Name: "current"},
	}
	downstream1 := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "41000002", Name: "downstream-1"},
	}
	downstream2 := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "41000003", Name: "downstream-2"},
	}
	emptyID := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "", Name: "empty-id"},
	}
	nilDataset := gql.DatasetMaterialization{
		Dataset: nil,
	}

	cases := []struct {
		name      string
		input     []gql.DatasetMaterialization
		datasetId string
		wantIDs   []string
	}{
		{
			name:      "empty_list",
			input:     nil,
			datasetId: "41000001",
			wantIDs:   nil,
		},
		{
			name:      "empty_dataset_id_during_create",
			input:     []gql.DatasetMaterialization{emptyID, current},
			datasetId: "",
			wantIDs:   nil,
		},
		{
			name:      "downstream_only",
			input:     []gql.DatasetMaterialization{downstream1, downstream2},
			datasetId: "41000001",
			wantIDs:   nil,
		},
		{
			name:      "current_only",
			input:     []gql.DatasetMaterialization{current},
			datasetId: "41000001",
			wantIDs:   []string{"41000001"},
		},
		{
			name:      "current_and_downstream",
			input:     []gql.DatasetMaterialization{downstream1, current, downstream2},
			datasetId: "41000001",
			wantIDs:   []string{"41000001"},
		},
		{
			name:      "nil_dataset_entry_ignored",
			input:     []gql.DatasetMaterialization{nilDataset, downstream1, current},
			datasetId: "41000001",
			wantIDs:   []string{"41000001"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := filterDematerializedDataset(tc.input, tc.datasetId)
			var gotIDs []string
			for _, dm := range got {
				gotIDs = append(gotIDs, dm.GetDataset().Id)
			}
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Errorf("filterDematerializedDataset() IDs = %v, want %v", gotIDs, tc.wantIDs)
			}
		})
	}
}

type datasetTestReq struct {
	OperationName string `json:"operationName"`
	Variables     struct {
		Dep *struct {
			SaveMode              string `json:"saveMode"`
			RematerializationMode string `json:"rematerializationMode"`
		} `json:"dep"`
	} `json:"variables"`
}

func datasetRematTestServer(t *testing.T, dematerialized []gql.DatasetMaterialization, defaultMode *string) (*observeclient.Client, *[]datasetTestReq) {
	t.Helper()

	var reqs []datasetTestReq
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req datasetTestReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		reqs = append(reqs, req)
		w.Header().Set("Content-Type", "application/json")

		switch req.OperationName {
		case "saveDatasetDryRun":
			resp := map[string]interface{}{
				"data": map[string]interface{}{
					"datasetSaveResult": map[string]interface{}{
						"dematerializedDatasets": dematerialized,
					},
				},
			}
			if err := json.NewEncoder(w).Encode(resp); err != nil {
				t.Errorf("encode dry-run response: %v", err)
			}
		case "saveDataset":
			_, _ = w.Write([]byte(`{
				"data": {
					"datasetSaveResult": {
						"dataset": {
							"workspaceId": "41000215",
							"id": "41000001",
							"name": "ds",
							"lastSaved": "2026-01-02T03:04:05Z",
							"accelerationDisabled": false,
							"accelerationDisabledSource": "Empty",
							"accelerationType": "InsertOnly",
							"objectTags": [],
							"transform": {
								"current": {
									"query": {
										"outputStage": "stage-0",
										"opalVersion": "v2021_01_01",
										"stages": [{
											"id": "stage-0",
											"pipeline": "make_col x: 2",
											"input": [{"inputName": "test", "datasetId": "41000002"}]
										}]
									}
								}
							}
						},
						"errorDatasets": []
					}
				}
			}`))
		default:
			t.Errorf("unexpected GraphQL operation %q", req.OperationName)
		}
	}))
	t.Cleanup(server.Close)

	m, err := gql.New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return &observeclient.Client{
		Config: &observeclient.Config{
			DefaultRematerializationMode: defaultMode,
		},
		Meta: m,
	}, &reqs
}

func TestDatasetMustSkipRematerializationPlan(t *testing.T) {
	mustSkip := "must_skip_rematerialization"
	current := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "41000001", Name: "ds"},
	}
	downstream := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "41000099", Name: "downstream-ds"},
	}

	cases := []struct {
		name           string
		isCreate       bool
		resourceMode   string
		defaultMode    *string
		dematerialized []gql.DatasetMaterialization
		wantErrContain string
		wantErrExclude string
	}{
		{
			name:           "downstream_only_allowed",
			resourceMode:   mustSkip,
			dematerialized: []gql.DatasetMaterialization{downstream},
		},
		{
			name:           "current_only_rejected",
			resourceMode:   mustSkip,
			dematerialized: []gql.DatasetMaterialization{current},
			wantErrContain: "The following dataset(s) will be rematerialized: 41000001 (ds)",
		},
		{
			name:           "current_and_downstream_rejected_reports_only_current",
			resourceMode:   mustSkip,
			dematerialized: []gql.DatasetMaterialization{downstream, current},
			wantErrContain: "The following dataset(s) will be rematerialized: 41000001 (ds)",
			wantErrExclude: "41000099",
		},
		{
			name:           "provider_default_downstream_only_allowed",
			defaultMode:    &mustSkip,
			dematerialized: []gql.DatasetMaterialization{downstream},
		},
		{
			name:           "provider_default_current_rejected",
			defaultMode:    &mustSkip,
			dematerialized: []gql.DatasetMaterialization{current},
			wantErrContain: "The following dataset(s) will be rematerialized: 41000001 (ds)",
		},
		{
			name:           "create_not_rejected",
			isCreate:       true,
			resourceMode:   mustSkip,
			dematerialized: []gql.DatasetMaterialization{downstream},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, reqs := datasetRematTestServer(t, tc.dematerialized, tc.defaultMode)
			cfg := baseDatasetConfig("make_col x: 2")
			if tc.resourceMode != "" {
				cfg["rematerialization_mode"] = tc.resourceMode
			}

			var state *terraform.InstanceState
			if !tc.isCreate {
				attrs := baseDatasetState("make_col x: 1")
				state = &terraform.InstanceState{ID: attrs["id"], Attributes: attrs}
			}

			_, err := resourceDataset().Diff(context.Background(), state, terraform.NewResourceConfigRaw(cfg), client)
			if tc.wantErrContain == "" {
				if err != nil {
					t.Fatalf("unexpected diff error: %v", err)
				}
			} else {
				if err == nil {
					t.Fatalf("expected diff error containing %q, got nil", tc.wantErrContain)
				}
				if !strings.Contains(err.Error(), tc.wantErrContain) {
					t.Errorf("diff error %q does not contain %q", err.Error(), tc.wantErrContain)
				}
				if tc.wantErrExclude != "" && strings.Contains(err.Error(), tc.wantErrExclude) {
					t.Errorf("diff error %q unexpectedly contains %q", err.Error(), tc.wantErrExclude)
				}
			}

			if len(*reqs) != 1 || (*reqs)[0].OperationName != "saveDatasetDryRun" {
				t.Errorf("expected single saveDatasetDryRun request, got %+v", *reqs)
			}
		})
	}
}

func TestDatasetMustSkipRematerializationUpdate(t *testing.T) {
	mustSkip := "must_skip_rematerialization"
	current := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "41000001", Name: "ds"},
	}
	downstream := gql.DatasetMaterialization{
		Dataset: &gql.DatasetIdName{Id: "41000099", Name: "downstream-ds"},
	}

	cases := []struct {
		name           string
		resourceMode   string
		defaultMode    *string
		dematerialized []gql.DatasetMaterialization
		wantOps        []string
		wantErrContain string
		wantErrExclude string
	}{
		{
			name:           "downstream_only_allowed_and_saves_with_skip",
			resourceMode:   mustSkip,
			dematerialized: []gql.DatasetMaterialization{downstream},
			wantOps:        []string{"saveDatasetDryRun", "saveDataset"},
		},
		{
			name:           "current_only_rejected_without_save",
			resourceMode:   mustSkip,
			dematerialized: []gql.DatasetMaterialization{current},
			wantOps:        []string{"saveDatasetDryRun"},
			wantErrContain: "The following dataset(s) will be rematerialized: 41000001 (ds)",
		},
		{
			name:           "current_and_downstream_rejected_reports_only_current",
			resourceMode:   mustSkip,
			dematerialized: []gql.DatasetMaterialization{downstream, current},
			wantOps:        []string{"saveDatasetDryRun"},
			wantErrContain: "The following dataset(s) will be rematerialized: 41000001 (ds)",
			wantErrExclude: "41000099",
		},
		{
			name:           "provider_default_downstream_only_allowed",
			defaultMode:    &mustSkip,
			dematerialized: []gql.DatasetMaterialization{downstream},
			wantOps:        []string{"saveDatasetDryRun", "saveDataset"},
		},
		{
			name:           "provider_default_current_rejected",
			defaultMode:    &mustSkip,
			dematerialized: []gql.DatasetMaterialization{current},
			wantOps:        []string{"saveDatasetDryRun"},
			wantErrContain: "The following dataset(s) will be rematerialized: 41000001 (ds)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, reqs := datasetRematTestServer(t, tc.dematerialized, tc.defaultMode)
			raw := baseDatasetConfig("make_col x: 2")
			if tc.resourceMode != "" {
				raw["rematerialization_mode"] = tc.resourceMode
			}
			data := schema.TestResourceDataRaw(t, resourceDataset().Schema, raw)
			data.SetId("41000001")
			if err := data.Set("workspace", "o:::workspace:41000215"); err != nil {
				t.Fatal(err)
			}

			diags := resourceDatasetUpdate(context.Background(), data, client)

			var gotOps []string
			for _, req := range *reqs {
				gotOps = append(gotOps, req.OperationName)
			}
			if !slices.Equal(gotOps, tc.wantOps) {
				t.Fatalf("operations = %v, want %v", gotOps, tc.wantOps)
			}

			if tc.wantErrContain == "" {
				if diags.HasError() {
					t.Fatalf("unexpected update error diags: %+v", diags)
				}
				saveReq := (*reqs)[1]
				if saveReq.Variables.Dep == nil || saveReq.Variables.Dep.RematerializationMode != string(gql.RematerializationModeSkiprematerialization) {
					t.Errorf("saveDataset rematerializationMode = %+v, want %q", saveReq.Variables.Dep, gql.RematerializationModeSkiprematerialization)
				}
			} else {
				if !diags.HasError() {
					t.Fatalf("expected update error containing %q, got no errors", tc.wantErrContain)
				}
				var details []string
				for _, d := range diags {
					details = append(details, d.Summary+": "+d.Detail)
				}
				errText := strings.Join(details, "\n")
				if !strings.Contains(errText, tc.wantErrContain) {
					t.Errorf("update error %q does not contain %q", errText, tc.wantErrContain)
				}
				if tc.wantErrExclude != "" && strings.Contains(errText, tc.wantErrExclude) {
					t.Errorf("update error %q unexpectedly contains %q", errText, tc.wantErrExclude)
				}
			}
		})
	}
}
