package observe

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/observeinc/terraform-provider-observe/client/rest"
)

func (f *fakeReferenceTableAPI) createMetadataBodiesSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.createMetadataBodies...)
}

func (f *fakeReferenceTableAPI) patchBodiesSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.patchBodies...)
}

func (f *fakeReferenceTableAPI) objectTagsSnapshot() map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objectTags
}

func checkReferenceTableCreateMetadataBodies(api *fakeReferenceTableAPI, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := api.createMetadataBodiesSnapshot(); !reflect.DeepEqual(got, want) {
			return fmt.Errorf("create metadata bodies = %q, want %q", got, want)
		}
		return nil
	}
}

func checkReferenceTablePatchBodies(api *fakeReferenceTableAPI, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := api.patchBodiesSnapshot(); !reflect.DeepEqual(got, want) {
			return fmt.Errorf("PATCH bodies = %q, want %q", got, want)
		}
		return nil
	}
}

func checkReferenceTableServerObjectTags(api *fakeReferenceTableAPI, want map[string][]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := api.objectTagsSnapshot()
		if len(got) == 0 && len(want) == 0 {
			return nil
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("server object tags = %v, want %v", got, want)
		}
		return nil
	}
}

const (
	hostsLabelAndKeyMetadata = `"label":"hosts","description":"","primaryKey":["host"],"labelField":"owner"`
	hostsObjectTagsHCL       = `
  object_tags = {
    env  = "e2e"
    team = "ingest,platform"
  }`
	hostsTagsBodyFragment = `"objectTags":{"env":["e2e"],"team":["ingest","platform"]}`
)

func TestReferenceTableCreateSetsObjectTagsWithMetadataPatch(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", source, hostsObjectTagsHCL),
			Check: resource.ComposeTestCheckFunc(
				checkReferenceTableCreateMetadataBodies(api, `{`+hostsLabelAndKeyMetadata+`}`),
				checkReferenceTablePatchBodies(api, `{`+hostsTagsBodyFragment+`}`),
				checkReferenceTableServerObjectTags(api, map[string][]string{"env": {"e2e"}, "team": {"ingest", "platform"}}),
				resource.TestCheckResourceAttr("observe_reference_table.hosts", "object_tags.%", "2"),
				resource.TestCheckResourceAttr("observe_reference_table.hosts", "object_tags.env", "e2e"),
				resource.TestCheckResourceAttr("observe_reference_table.hosts", "object_tags.team", "ingest,platform"),
			),
		},
	})
}

func TestReferenceTableCreateWithoutObjectTagsSendsNoTagsPatch(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", source, ""),
			Check: resource.ComposeTestCheckFunc(
				checkReferenceTableCreateMetadataBodies(api, `{`+hostsLabelAndKeyMetadata+`}`),
				checkReferenceTablePatchBodies(api),
				resource.TestCheckResourceAttr("observe_reference_table.hosts", "object_tags.%", "0"),
			),
		},
	})
}

func TestReferenceTableObjectTagsOnlyChangeIsMetadataOnlyAndReplacesTheSet(t *testing.T) {
	for _, fileAttribute := range []string{"source_file", "initial_source_file"} {
		t.Run(fileAttribute, func(t *testing.T) {
			api := &fakeReferenceTableAPI{}
			source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
			testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
				{
					Config: referenceTableConfig(fileAttribute, source, hostsObjectTagsHCL),
					Check:  checkReferenceTableAPICalls(api, 1, 1),
				},
				{
					Config: referenceTableConfig(fileAttribute, source, `
  object_tags = {
    env = "prod"
  }`),
					Check: resource.ComposeTestCheckFunc(
						checkReferenceTableAPICalls(api, 1, 2),
						checkReferenceTablePatchBodies(api, `{`+hostsTagsBodyFragment+`}`, `{"objectTags":{"env":["prod"]}}`),
						checkReferenceTableServerObjectTags(api, map[string][]string{"env": {"prod"}}),
						resource.TestCheckResourceAttr("observe_reference_table.hosts", "object_tags.%", "1"),
						resource.TestCheckResourceAttr("observe_reference_table.hosts", "object_tags.env", "prod"),
					),
				},
			})
		})
	}
}

func TestReferenceTableRemovingObjectTagsClearsThem(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", source, hostsObjectTagsHCL),
			Check:  checkReferenceTableAPICalls(api, 1, 1),
		},
		{
			Config: referenceTableConfig("source_file", source, ""),
			Check: resource.ComposeTestCheckFunc(
				checkReferenceTableAPICalls(api, 1, 2),
				checkReferenceTablePatchBodies(api, `{`+hostsTagsBodyFragment+`}`, `{"objectTags":{}}`),
				checkReferenceTableServerObjectTags(api, nil),
				resource.TestCheckResourceAttr("observe_reference_table.hosts", "object_tags.%", "0"),
			),
		},
	})
}

func (f *fakeReferenceTableAPI) tagOutsideTerraform() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objectTags = map[string][]string{"env": {"ui"}}
}

func TestReferenceTableTagsSetOutsideTerraformAreRemovedWhenConfigHasNone(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", source, ""),
			Check:  checkReferenceTableAPICalls(api, 1, 0),
		},
		{
			PreConfig: api.tagOutsideTerraform,
			Config:    referenceTableConfig("source_file", source, ""),
			Check: resource.ComposeTestCheckFunc(
				checkReferenceTablePatchBodies(api, `{"objectTags":{}}`),
				checkReferenceTableServerObjectTags(api, nil),
			),
		},
	})
}

func TestReferenceTableObjectTagsIgnoreValueOrderAndSpacing(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", source, hostsObjectTagsHCL),
		},
		{
			Config: referenceTableConfig("source_file", source, `
  object_tags = {
    env  = "e2e"
    team = "platform, ingest"
  }`),
			Check: checkReferenceTableAPICalls(api, 1, 1),
		},
	})
}

func TestReferenceTableUploadWithObjectTagsChangeReplacesThenPatchesTags(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	original := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	changed := writeReferenceTableCSV(t, "hosts.csv", changedHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", original, hostsObjectTagsHCL),
		},
		{
			Config: referenceTableConfig("source_file", changed, `
  object_tags = {
    env = "prod"
  }`),
			Check: resource.ComposeTestCheckFunc(
				checkReferenceTableAPICalls(api, 2, 2),
				checkReferenceTablePatchBodies(api, `{`+hostsTagsBodyFragment+`}`, `{"objectTags":{"env":["prod"]}}`),
				checkReferenceTableServerObjectTags(api, map[string][]string{"env": {"prod"}}),
			),
		},
	})
}

func TestReferenceTableUploadWithoutObjectTagsChangeSendsNoTags(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	original := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	changed := writeReferenceTableCSV(t, "hosts.csv", changedHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", original, hostsObjectTagsHCL),
		},
		{
			Config: referenceTableConfig("source_file", changed, hostsObjectTagsHCL),
			Check:  checkReferenceTableAPICalls(api, 2, 1),
		},
	})
}

func TestReferenceTableImportReadsObjectTags(t *testing.T) {
	api := &fakeReferenceTableAPI{}
	source := writeReferenceTableCSV(t, "hosts.csv", originalHostsCSV)
	testReferenceTableWithFakeAPI(t, api, []resource.TestStep{
		{
			Config: referenceTableConfig("source_file", source, hostsObjectTagsHCL),
		},
		{
			ResourceName:            "observe_reference_table.hosts",
			ImportState:             true,
			ImportStateVerify:       true,
			ImportStateVerifyIgnore: []string{"source_file"},
		},
	})
}

func TestDataSourceReferenceTableReadsObjectTags(t *testing.T) {
	api := &fakeReferenceTableAPI{table: rest.ReferenceTable{
		Id:        fakeReferenceTableID,
		Label:     "hosts",
		DatasetId: "41000002",
	}, objectTags: map[string][]string{"env": {"e2e"}, "team": {"ingest", "platform"}}}
	client := newFakeReferenceTableClient(t, api)
	data := schema.TestResourceDataRaw(t, dataSourceReferenceTable().Schema, map[string]interface{}{"id": fakeReferenceTableID})
	if diags := dataSourceReferenceTableRead(context.Background(), data, client); diags.HasError() {
		t.Fatalf("read reference table data source: %v", diags)
	}
	want := map[string]interface{}{"env": "e2e", "team": "ingest,platform"}
	if got := data.Get("object_tags").(map[string]interface{}); !reflect.DeepEqual(got, want) {
		t.Errorf("object_tags = %v, want %v", got, want)
	}
}
