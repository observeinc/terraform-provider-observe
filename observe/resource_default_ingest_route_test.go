package observe

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

// The test uses k8sentity so that it does not race TestAccObserveIngestRoute over otellogs routes.
// Destroying its datastreams deletes the tenant's k8sentity default route, so each run also
// covers creating a missing default route.
func TestAccObserveDefaultIngestRoute(t *testing.T) {
	namePrefix := acctest.RandomWithPrefix("tf-default-ingest-route")
	resourceName := "observe_default_ingest_route.k8sentity"

	resource.Test(t, resource.TestCase{
		PreCheck:  func() { testAccPreCheck(t) },
		Providers: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccDefaultIngestRouteConfig(namePrefix, `
  destination_id           = data.observe_oid.primary_dataset.id
  secondary_destination_id = data.observe_oid.secondary_dataset.id`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "type", "k8sentity"),
					resource.TestCheckResourceAttrSet(resourceName, "route_id"),
					resource.TestCheckResourceAttrPair(resourceName, "destination_id", "data.observe_oid.primary_dataset", "id"),
					resource.TestCheckResourceAttrPair(resourceName, "secondary_destination_id", "data.observe_oid.secondary_dataset", "id"),
				),
			},
			{
				Config: testAccDefaultIngestRouteConfig(namePrefix, `
  destination_id = data.observe_oid.secondary_dataset.id`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrPair(resourceName, "destination_id", "data.observe_oid.secondary_dataset", "id"),
					resource.TestCheckResourceAttr(resourceName, "secondary_destination_id", ""),
				),
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccDefaultIngestRouteConfig(namePrefix, destinations string) string {
	return fmt.Sprintf(configPreamble+`
resource "observe_datastream" "primary" {
  workspace = data.observe_workspace.default.oid
  name      = "%[1]s-primary"
  type      = "K8sEntity"
}

resource "observe_datastream" "secondary" {
  workspace = data.observe_workspace.default.oid
  name      = "%[1]s-secondary"
  type      = "K8sEntity"
}

data "observe_oid" "primary_dataset" {
  oid = observe_datastream.primary.dataset
}

data "observe_oid" "secondary_dataset" {
  oid = observe_datastream.secondary.dataset
}

resource "observe_default_ingest_route" "k8sentity" {
  type = "k8sentity"%[2]s
}
`, namePrefix, destinations)
}
