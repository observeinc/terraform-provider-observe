package observe

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	observe "github.com/observeinc/terraform-provider-observe/client"
	"github.com/observeinc/terraform-provider-observe/client/binding"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
	"github.com/observeinc/terraform-provider-observe/client/oid"
	"github.com/observeinc/terraform-provider-observe/observe/descriptions"
)

func dataSourceMonitorV2Action() *schema.Resource {
	return &schema.Resource{
		ReadContext: dataSourceMonitorV2ActionRead,
		Schema: map[string]*schema.Schema{
			// used to lookup the action
			"id": { // ObjectId!
				Type:             schema.TypeString,
				Optional:         true,
				Computed:         true,
				ExactlyOneOf:     []string{"name", "id"},
				ValidateDiagFunc: validateID(),
				Description:      descriptions.Get("common", "schema", "id") + " One of either `id` or `name` must be provided.",
			},
			"workspace": { // ObjectId!
				Type:             schema.TypeString,
				Optional:         true,
				Computed:         true,
				DiffSuppressFunc: diffSuppressWorkspace,
				Deprecated:       "workspace is no longer required and will be ignored. It may be removed in a future version.",
				ValidateDiagFunc: validateOID(oid.TypeWorkspace),
				Description:      descriptions.Get("common", "schema", "workspace") + " Must be specified if looking up by name.",
			},
			"name": { // String!
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ExactlyOneOf: []string{"name", "id"},
				Description:  descriptions.Get("monitor_v2_action", "schema", "name") + " One of either `id` or `name` must be provided.",
			},
			// fields of MonitorV2ActionInput
			"type": { // MonitorV2ActionType!
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions.Get("monitor_v2_action", "schema", "type"),
			},
			"email": { // MonitorV2EmailDestinationInput
				Type:        schema.TypeList,
				Optional:    true,
				Computed:    true,
				Elem:        monitorV2EmailActionDatasource(),
				Description: descriptions.Get("monitor_v2_action", "schema", "email"),
			},
			"webhook": { // MonitorV2WebhookDestinationInput
				Type:        schema.TypeList,
				Optional:    true,
				Computed:    true,
				Elem:        monitorV2WebhookActionDatasource(),
				Description: descriptions.Get("monitor_v2_action", "schema", "webhook"),
			},
			"description": { // String
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions.Get("monitor_v2_action", "schema", "description"),
			},
			// end of monitorV2ActionInput
			"oid": { // ObjectId!
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions.Get("common", "schema", "oid"),
			},
			"destination": { // ObjectId!
				Type:     schema.TypeString,
				Computed: true,
			},
			"_bindings": { // internal, used for generating bindings for cross-tenant export
				Type:        schema.TypeString,
				Computed:    true,
				Description: descriptions.Get("monitor_v2_action", "schema", "_bindings"),
			},
		},
	}
}

func monitorV2EmailActionDatasource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"subject": { // String
				Type:     schema.TypeString,
				Computed: true,
			},
			"body": { // String
				Type:     schema.TypeString,
				Computed: true,
			},
			"fragments": { // JsonObject
				Type:     schema.TypeString,
				Computed: true,
			},
			"users": { // [UserId!]
				Type:     schema.TypeList,
				Computed: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
			},
			"addresses": { // [String!]
				Type:     schema.TypeList,
				Computed: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
			},
		},
	}
}

func monitorV2WebhookActionDatasource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"headers": { // [MonitorV2WebhookHeaderInput!]
				Type:     schema.TypeList,
				Optional: true,
				Computed: true,
				Elem:     monitorV2WebhookHeaderDatasource(),
			},
			"body": { // String
				Type:     schema.TypeString,
				Computed: true,
			},
			"fragments": { // JsonObject
				Type:     schema.TypeString,
				Computed: true,
			},
			"url": { // String!
				Type:     schema.TypeString,
				Computed: true,
			},
			"method": { // MonitorV2HttpType!
				Type:     schema.TypeString,
				Computed: true,
			},
		},
	}
}

func monitorV2WebhookHeaderDatasource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"header": { // String!
				Type:     schema.TypeString,
				Computed: true,
			},
			"value": { // String!
				Type:     schema.TypeString,
				Computed: true,
			},
			"redact": { // Boolean
				Type:        schema.TypeBool,
				Computed:    true,
				Description: descriptions.Get("monitor_v2_action", "schema", "webhook_header_redact"),
			},
		},
	}
}

func dataSourceMonitorV2ActionRead(ctx context.Context, data *schema.ResourceData, meta interface{}) (diags diag.Diagnostics) {
	var (
		client = meta.(*observe.Client)
		name   = data.Get("name").(string)
		getID  = data.Get("id").(string)
	)

	var act *gql.MonitorV2Action
	var err error

	if getID != "" {
		act, err = client.GetMonitorV2Action(ctx, getID)
		if err != nil {
			return diag.FromErr(err)
		}
	} else if name != "" {
		wsid, resolveErr := client.ResolveWorkspaceID(ctx, maybeString(data.GetOk("workspace")))
		if resolveErr != nil {
			return diag.FromErr(resolveErr)
		}
		actions, err := client.SearchMonitorV2Action(ctx, &wsid, &name)
		if err != nil {
			return diag.FromErr(err)
		}
		if len(actions) != 1 {
			return diag.Errorf("found %d monitor actions with name %q", len(actions), name)
		}
		act = &actions[0]
	}

	if act == nil {
		return diag.Errorf("failed to lookup monitor action from provided get/search parameters")
	}

	data.SetId(act.Id)
	diags = monitorV2ActionToResourceData(act, data)
	if diags.HasError() {
		return diags
	}

	if client.ExportObjectBindings {
		if err := generateMonitorV2ActionBindings(ctx, act, data, client); err != nil {
			return diag.FromErr(err)
		}
	}

	return diags
}

// generateMonitorV2ActionBindings generates bindings for use in cross-tenant exports. See binding.go for details.
func generateMonitorV2ActionBindings(ctx context.Context, act *gql.MonitorV2Action, data *schema.ResourceData, client *observe.Client) error {
	bindFor := binding.NewKindSet(binding.KindWorkspace, binding.KindUser)
	gen, err := binding.NewGenerator(ctx, binding.KindMonitorV2Action, act.Name, client, bindFor)
	if err != nil {
		return fmt.Errorf("failed to initialize binding generator: %w", err)
	}

	workspaceOid := oid.WorkspaceOid(act.WorkspaceId)
	values := map[string]interface{}{}
	if emailVal := data.Get("email"); emailVal != nil {
		values["email"] = emailVal
	}
	gen.CollectOid(workspaceOid)
	for _, v := range values {
		gen.Collect(v)
	}
	if err := gen.Resolve(ctx); err != nil {
		return err
	}

	// walk the email field to replace user OIDs with local variable references
	workspaceRef, _ := gen.TryBindOid(workspaceOid)
	for _, v := range values {
		gen.Generate(v)
	}
	bindingsJson, err := gen.GetBindingsJson()
	if err != nil {
		return err
	}
	values["workspace"] = workspaceRef
	values["_bindings"] = string(bindingsJson)
	return setAll(data, values)
}
