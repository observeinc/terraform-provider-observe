package observe

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	observeclient "github.com/observeinc/terraform-provider-observe/client"
	"github.com/observeinc/terraform-provider-observe/client/rest"
	"github.com/observeinc/terraform-provider-observe/observe/descriptions"
)

func resourceDefaultIngestRoute() *schema.Resource {
	return &schema.Resource{
		Description:   descriptions.Get("default_ingest_route", "description"),
		CreateContext: resourceDefaultIngestRouteCreate,
		ReadContext:   resourceDefaultIngestRouteRead,
		UpdateContext: resourceDefaultIngestRouteUpdate,
		DeleteContext: resourceDefaultIngestRouteDelete,
		Importer:      &schema.ResourceImporter{StateContext: resourceIngestRouteTypeImport},
		Schema: map[string]*schema.Schema{
			"type":                     {Type: schema.TypeString, Required: true, ForceNew: true, ValidateDiagFunc: validateStringInSlice(ingestRouteTypes, false), Description: describeEnums(ingestRouteTypes, descriptions.Get("default_ingest_route", "schema", "type"))},
			"route_id":                 {Type: schema.TypeString, Computed: true, Description: descriptions.Get("default_ingest_route", "schema", "route_id")},
			"destination_id":           {Type: schema.TypeString, Required: true, ValidateDiagFunc: validateID(), Description: descriptions.Get("default_ingest_route", "schema", "destination_id")},
			"secondary_destination_id": {Type: schema.TypeString, Optional: true, ValidateDiagFunc: validateID(), Description: descriptions.Get("default_ingest_route", "schema", "secondary_destination_id")},
		},
	}
}

func resourceDefaultIngestRouteCreate(ctx context.Context, data *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client := meta.(*observeclient.Client).Rest
	routeType := data.Get("type").(string)
	route, err := findDefaultIngestRoute(ctx, client, routeType)
	if err != nil {
		return diag.Errorf("failed to list ingest routes [type=%s]: %s", routeType, err)
	}
	if route == nil {
		// An empty pipeline creates the type's default route. The API sets only the primary
		// destination this way, so the update below sets the secondary.
		route, err = client.CreateIngestRoute(ctx, routeType, &rest.IngestRouteCreateRequest{DestinationId: data.Get("destination_id").(string)})
		if err != nil {
			return diag.Errorf("failed to create default ingest route [type=%s]: %s", routeType, err)
		}
	}
	data.SetId(routeType)
	if err := data.Set("route_id", route.Id); err != nil {
		return diag.FromErr(err)
	}
	return resourceDefaultIngestRouteUpdate(ctx, data, meta)
}

func resourceDefaultIngestRouteRead(ctx context.Context, data *schema.ResourceData, meta interface{}) (diags diag.Diagnostics) {
	routeType := data.Get("type").(string)
	route, err := findDefaultIngestRoute(ctx, meta.(*observeclient.Client).Rest, routeType)
	if err != nil {
		return diag.Errorf("failed to list ingest routes [type=%s]: %s", routeType, err)
	}
	if route == nil {
		// Deleting a default route's primary destination dataset deletes the route.
		data.SetId("")
		return nil
	}
	set := func(key string, value interface{}) {
		if err := data.Set(key, value); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}
	set("route_id", route.Id)
	set("destination_id", route.DestinationId)
	set("secondary_destination_id", route.SecondaryDestinationId)
	return diags
}

func resourceDefaultIngestRouteUpdate(ctx context.Context, data *schema.ResourceData, meta interface{}) diag.Diagnostics {
	routeType := data.Get("type").(string)
	routeID := data.Get("route_id").(string)
	req := &rest.IngestRouteUpdateRequest{
		DestinationId:                   stringPtr(data.Get("destination_id").(string)),
		SecondaryDestinationIdSpecified: true,
	}
	if secondaryDestinationID, ok := data.GetOk("secondary_destination_id"); ok {
		req.SecondaryDestinationId = stringPtr(secondaryDestinationID.(string))
	}
	if _, err := meta.(*observeclient.Client).Rest.UpdateIngestRoute(ctx, routeType, routeID, req); err != nil {
		return diag.Errorf("failed to update default ingest route [type=%s, id=%s]: %s", routeType, routeID, err)
	}
	return resourceDefaultIngestRouteRead(ctx, data, meta)
}

// resourceDefaultIngestRouteDelete only forgets the route: the API cannot delete a default route.
func resourceDefaultIngestRouteDelete(ctx context.Context, data *schema.ResourceData, meta interface{}) diag.Diagnostics {
	data.SetId("")
	return nil
}

// findDefaultIngestRoute returns the default route of routeType, or nil if the type has none.
func findDefaultIngestRoute(ctx context.Context, client *rest.Client, routeType string) (*rest.IngestRouteResource, error) {
	routes, err := client.ListIngestRoutes(ctx, routeType)
	if err != nil {
		return nil, err
	}
	for i := range routes {
		if routes[i].Pipeline == "" {
			return &routes[i], nil
		}
	}
	return nil, nil
}
