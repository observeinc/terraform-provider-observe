package observe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	observe "github.com/observeinc/terraform-provider-observe/client"
	"github.com/observeinc/terraform-provider-observe/client/oid"
	"github.com/observeinc/terraform-provider-observe/client/rest"
)

// hostColumns is the fake table's schema when the upload declared none.
var hostColumns = []rest.ReferenceTableSchemaInput{{Name: "host", Type: "string"}, {Name: "owner", Type: "string"}}

const hostColumnsConfig = `
  schema {
    name = "host"
    type = "string"
  }
  schema {
    name = "owner"
    type = "string"
  }`

// ownerTeamColumns is the schema after a Replace load with allowSchemaChange
// that adds a column.
var ownerTeamColumns = append(append([]rest.ReferenceTableSchemaInput{}, hostColumns...), rest.ReferenceTableSchemaInput{Name: "team", Type: "string"})

func TestReferenceTableInitialSourceFileKeepsQueryLoadedRows(t *testing.T) {
	for _, tc := range []struct {
		name    string
		columns []rest.ReferenceTableSchemaInput
	}{
		{name: "same columns", columns: nil},
		{name: "allowSchemaChange", columns: ownerTeamColumns},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeReferenceTableAPI{}
			source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
			config := referenceTableConfig("initial_source_file", source, "")
			testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
				{
					Config: config,
					Check:  checkReferenceTableAPICalls(api, 1, 0),
				},
				{
					PreConfig: func() { api.loadQueryResult(tc.columns) },
					Config:    config,
					PlanOnly:  true,
				},
				{
					Config: config,
					Check: resource.ComposeTestCheckFunc(
						checkReferenceTableAPICalls(api, 1, 0),
						resource.TestCheckResourceAttr("observe_reference_table.hosts", "checksum", ""),
					),
				},
			})
		})
	}
}

// A configured schema is compared with the table's, so a load that changes the
// columns fails the plan until the configuration names the new columns.
func TestReferenceTableInitialSourceFileSchemaChangingLoadNeedsMatchingSchema(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("initial_source_file", source, hostColumnsConfig),
			Check:  checkReferenceTableAPICalls(api, 1, 0),
		},
		{
			PreConfig:   func() { api.loadQueryResult(ownerTeamColumns) },
			Config:      referenceTableConfig("initial_source_file", source, hostColumnsConfig),
			ExpectError: regexp.MustCompile(`schema cannot be changed on a reference table created from\s+initial_source_file`),
		},
		{
			Config: referenceTableConfig("initial_source_file", source, hostColumnsConfig+`
  schema {
    name = "team"
    type = "string"
  }`),
			Check: resource.ComposeTestCheckFunc(
				checkReferenceTableAPICalls(api, 1, 0),
				resource.TestCheckResourceAttr("observe_reference_table.hosts", "schema.#", "3"),
			),
		},
	})
}

func TestReferenceTableSourceFileReplacesQueryLoadedRows(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	config := referenceTableConfig("source_file", source, "")
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: config,
			Check:  checkReferenceTableAPICalls(api, 1, 0),
		},
		{
			PreConfig:          func() { api.loadQueryResult(nil) },
			Config:             config,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
		{
			Config: config,
			Check: resource.ComposeTestCheckFunc(
				checkReferenceTableAPICalls(api, 2, 0),
				resource.TestCheckResourceAttr("observe_reference_table.hosts", "checksum", md5Hex(originalHostsCSV)),
			),
		},
	})
}

// newFakeQueryLoadCreatedTable serves a table as a Create load leaves it: no
// checksum, the primary key and description from the load request, and no
// label field, which a load cannot set.
func newFakeQueryLoadCreatedTable() *fakeReferenceTableAPI {
	return &fakeReferenceTableAPI{
		table: rest.ReferenceTable{
			Id:          fakeReferenceTableID,
			Label:       "hosts",
			Description: "owners by host",
			DatasetId:   "41000002",
			PrimaryKey:  []string{"host"},
		},
		schema: hostColumns,
	}
}

func TestReferenceTableImportQueryLoadCreatedTable(t *testing.T) {
	importStep := func(config string) resource.TestStep {
		return resource.TestStep{
			Config:             config,
			ResourceName:       "observe_reference_table.hosts",
			ImportState:        true,
			ImportStateId:      fakeReferenceTableID,
			ImportStatePersist: true,
		}
	}
	importedConfig := func(fileAttrs, extra string) string {
		return fmt.Sprintf(`
resource "observe_reference_table" "hosts" {
  label       = "hosts"
  description = "owners by host"
  %s
  %s
}
`, fileAttrs, extra)
	}

	// Import leaves initial_source_file out of the state, so the first plan
	// adds it. Applying that stores it and calls no API.
	t.Run("initial_source_file", func(t *testing.T) {
		api := newFakeQueryLoadCreatedTable()
		placeholder := writeReferenceTableCSV(t, "hosts.csv", "host,owner\n")
		config := importedConfig(fmt.Sprintf("initial_source_file = %q", placeholder), `primary_key = ["host"]`)
		testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
			importStep(config),
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					checkReferenceTableAPICalls(api, 0, 0),
					resource.TestCheckResourceAttr("observe_reference_table.hosts", "initial_source_file", placeholder),
					resource.TestCheckResourceAttr("observe_reference_table.hosts", "checksum", ""),
					resource.TestCheckResourceAttr("observe_reference_table.hosts", "primary_key.0", "host"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		})
	})

	// primary_key is not computed: leaving it out removes the load's key.
	t.Run("primary_key left out", func(t *testing.T) {
		api := newFakeQueryLoadCreatedTable()
		placeholder := writeReferenceTableCSV(t, "hosts.csv", "host,owner\n")
		config := importedConfig(fmt.Sprintf("initial_source_file = %q", placeholder), "")
		testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
			importStep(config),
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					checkReferenceTableAPICalls(api, 0, 1),
					resource.TestCheckResourceAttr("observe_reference_table.hosts", "primary_key.#", "0"),
				),
			},
		})
	})

	// source_file compares its checksum with the table's "", so the first
	// apply uploads the file and replaces the loaded rows.
	t.Run("source_file", func(t *testing.T) {
		api := newFakeQueryLoadCreatedTable()
		source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
		config := importedConfig(fmt.Sprintf("source_file = %[1]q\n  checksum = filemd5(%[1]q)", source), `primary_key = ["host"]`)
		testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
			importStep(config),
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					checkReferenceTableAPICalls(api, 1, 0),
					resource.TestCheckResourceAttr("observe_reference_table.hosts", "checksum", md5Hex(originalHostsCSV)),
				),
			},
		})
	})
}

// referenceTableLoad is the part of a load (POST /v1/referencetable-loads) the
// acceptance test reads. The provider has no load client: loads are not a
// Terraform feature.
type referenceTableLoad struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeReferenceTableLoad(resp *http.Response) (*referenceTableLoad, error) {
	defer resp.Body.Close()
	var load referenceTableLoad
	if err := json.NewDecoder(resp.Body).Decode(&load); err != nil {
		return nil, err
	}
	return &load, nil
}

// replaceReferenceTableRowsFromQuery runs a Replace load of pipeline over
// datasetID into tableID and waits for it to finish. It skips the test when
// the tenant has reference_table_from_query off.
func replaceReferenceTableRowsFromQuery(t *testing.T, client *rest.Client, tableID, datasetID, pipeline string) {
	t.Helper()
	now := time.Now().UTC()
	body, err := json.Marshal(map[string]interface{}{
		"mode":             "Replace",
		"referenceTableId": tableID,
		"startTime":        now.Add(-time.Hour).Format(time.RFC3339),
		"endTime":          now.Format(time.RFC3339),
		"query": map[string]interface{}{
			"stages": []map[string]interface{}{{
				"id":       "main",
				"input":    []map[string]interface{}{{"inputName": "table", "dataset": map[string]string{"id": datasetID}}},
				"pipeline": pipeline,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Post("/v1/referencetable-loads", "application/json", bytes.NewReader(body))
	if rest.HasStatusCode(err, http.StatusForbidden) && rest.HasErrorType(err, "feature_not_enabled") {
		t.Skipf("POST /v1/referencetable-loads: the reference_table_from_query feature flag is off on this tenant: %s", err)
	}
	if err != nil {
		t.Fatalf("start reference table load: %s", err)
	}
	load, err := decodeReferenceTableLoad(resp)
	if err != nil {
		t.Fatalf("decode reference table load: %s", err)
	}
	for deadline := time.Now().Add(10 * time.Minute); load.Status != "Succeeded"; {
		if load.Status == "Failed" {
			t.Fatalf("reference table load %s failed: %+v", load.ID, load.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("reference table load %s is still %s after 10 minutes", load.ID, load.Status)
		}
		resp, err := client.Get("/v1/referencetable-loads/" + url.PathEscape(load.ID) + "?waitSeconds=30")
		if err != nil {
			t.Fatalf("get reference table load %s: %s", load.ID, err)
		}
		if load, err = decodeReferenceTableLoad(resp); err != nil {
			t.Fatalf("decode reference table load: %s", err)
		}
	}
}

func TestAccObserveReferenceTableInitialSourceFileKeepsQueryLoadedRows(t *testing.T) {
	label := acctest.RandomWithPrefix("tf")
	config := fmt.Sprintf(configPreamble+`
resource "observe_reference_table" "example" {
  label               = "%s"
  initial_source_file = "testdata/reference_table.csv"
  primary_key         = ["state_code"]
}
`, label)
	var tableID, datasetID string
	resource.Test(t, resource.TestCase{
		PreCheck:  func() { testAccPreCheck(t) },
		Providers: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					table := s.RootModule().Resources["observe_reference_table.example"].Primary
					dataset, err := oid.NewOID(table.Attributes["dataset"])
					if err != nil {
						return err
					}
					tableID, datasetID = table.ID, dataset.Id
					return nil
				},
			},
			{
				PreConfig: func() {
					client := testAccProvider.Meta().(*observe.Client)
					replaceReferenceTableRowsFromQuery(t, client.Rest, tableID, datasetID, `filter state_code = "CA"`)
				},
				Config:   config,
				PlanOnly: true,
			},
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr("observe_reference_table.example", "checksum", ""),
			},
		},
	})
}
