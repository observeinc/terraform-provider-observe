package observe

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	observe "github.com/observeinc/terraform-provider-observe/client"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
	"github.com/observeinc/terraform-provider-observe/client/meta/types"
	"github.com/observeinc/terraform-provider-observe/client/oid"
	"github.com/observeinc/terraform-provider-observe/client/rest"
	"github.com/observeinc/terraform-provider-observe/observe/descriptions"
)

const (
	monitorV2AllOfDeprecation = "The all_of aggregation is deprecated. Use min instead."
	monitorV2AnyOfDeprecation = "The any_of aggregation is deprecated. Use max instead."
)

func validateMonitorV2ValueAggregation(i interface{}, path cty.Path) (diags diag.Diagnostics) {
	diags = validateEnums(gql.AllMonitorV2ValueAggregations)(i, path)
	if len(diags) > 0 {
		return diags
	}

	switch strings.ToLower(i.(string)) {
	case "all_of":
		return diag.Diagnostics{{Severity: diag.Warning, Summary: "Argument is deprecated", Detail: monitorV2AllOfDeprecation, AttributePath: path}}
	case "any_of":
		return diag.Diagnostics{{Severity: diag.Warning, Summary: "Argument is deprecated", Detail: monitorV2AnyOfDeprecation, AttributePath: path}}
	default:
		return nil
	}
}

// monitorV2AiSreNoTriggerLevel is sent to the API as an empty trigger level list,
// so no level starts an investigation.
const monitorV2AiSreNoTriggerLevel = "no_level"

var monitorV2AiSreTriggerLevelValues = append(snakeCased(gql.AllMonitorV2AiSreTriggerLevels), monitorV2AiSreNoTriggerLevel)

func validateMonitorV2AiSreInvestigationWindow(i interface{}, path cty.Path) diag.Diagnostics {
	if i.(string) == "" {
		return nil
	}
	if diags := validateTimeDuration(i, path); diags.HasError() {
		return diags
	}
	if d, _ := time.ParseDuration(i.(string)); d < time.Hour || d > 24*time.Hour || d%time.Hour != 0 {
		return diag.Diagnostics{{
			Severity:      diag.Error,
			Summary:       "Invalid field",
			Detail:        fmt.Sprintf("expected a whole number of hours from 1h to 24h, got %s", i),
			AttributePath: path,
		}}
	}
	return nil
}

func resourceMonitorV2() *schema.Resource {
	return &schema.Resource{
		Description:   descriptions.Get("monitorv2", "description"),
		CreateContext: resourceMonitorV2Create,
		ReadContext:   resourceMonitorV2Read,
		UpdateContext: resourceMonitorV2Update,
		DeleteContext: resourceMonitorV2Delete,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		CustomizeDiff: resourceMonitorV2CustomizeDiff,
		Schema: map[string]*schema.Schema{
			// needed as input to MonitorV2Create, also part of MonitorV2 struct
			"workspace": { // ObjectId!
				Type:             schema.TypeString,
				Optional:         true,
				Computed:         true,
				ValidateDiagFunc: validateOID(oid.TypeWorkspace),
				DiffSuppressFunc: diffSuppressWorkspace,
				Deprecated:       "workspace is no longer required and will be ignored. It may be removed in a future version.",
				Description:      descriptions.Get("monitorv2", "schema", "workspace"),
			},
			"name": { // String!
				Type:        schema.TypeString,
				Required:    true,
				Description: descriptions.Get("monitorv2", "schema", "name"),
			},
			// fields of MonitorV2Input excluding the components of MonitorV2DefinitionInput
			"rule_kind": { // MonitorV2RuleKind!
				Type:             schema.TypeString,
				Required:         true,
				ValidateDiagFunc: validateEnums(gql.AllMonitorV2RuleKinds),
				DiffSuppressFunc: diffSuppressEnums,
				Description:      descriptions.Get("monitorv2", "schema", "rule_kind"),
			},
			"icon_url": { // String
				Type:        schema.TypeString,
				Optional:    true,
				Description: descriptions.Get("monitorv2", "schema", "icon_url"),
			},
			"description": { // String
				Type:        schema.TypeString,
				Optional:    true,
				Description: descriptions.Get("monitorv2", "schema", "description"),
			},
			"disabled": { // Boolean
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: descriptions.Get("monitorv2", "schema", "disabled"),
			},
			"ai_triaging_mode": { // MonitorV2AiTriagingMode
				Type:             schema.TypeString,
				Optional:         true,
				Default:          "none",
				ValidateDiagFunc: validateEnums(gql.AllMonitorV2AiTriagingModes),
				DiffSuppressFunc: diffSuppressEnums,
				Description:      describeEnums(gql.AllMonitorV2AiTriagingModes, descriptions.Get("monitorv2", "schema", "ai_triaging_mode")),
			},
			"ai_sre_trigger_levels": { // [MonitorV2AlarmLevel!]
				Type:     schema.TypeSet,
				Optional: true,
				MinItems: 1,
				Elem: &schema.Schema{
					Type:             schema.TypeString,
					ValidateDiagFunc: validateStringInSlice(monitorV2AiSreTriggerLevelValues, false),
				},
				Description: describeEnums(monitorV2AiSreTriggerLevelValues, descriptions.Get("monitorv2", "schema", "ai_sre_trigger_levels")),
			},
			"ai_sre_max_investigations_per_monitor": { // Int64
				Type:             schema.TypeInt,
				Optional:         true,
				Default:          0,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(0)),
				Description:      descriptions.Get("monitorv2", "schema", "ai_sre_max_investigations_per_monitor"),
			},
			"ai_sre_investigation_window": { // Int64 (seconds)
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validateMonitorV2AiSreInvestigationWindow,
				DiffSuppressFunc: diffSuppressDuration,
				Description:      descriptions.Get("monitorv2", "schema", "ai_sre_investigation_window"),
			},
			// until specified otherwise, the following are for building MonitorV2DefinitionInput
			"stage": { // for building inputQuery (MultiStageQueryInput!))
				Type:        schema.TypeList,
				MinItems:    1,
				Required:    true,
				Description: descriptions.Get("transform", "schema", "stage", "description"),
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"alias": {
							Type:     schema.TypeString,
							Optional: true,
							DiffSuppressFunc: func(k, old, new string, d *schema.ResourceData) bool {
								// ignore alias for last stage, because it won't be set anyway
								stage := d.Get("stage").([]interface{})
								return k == fmt.Sprintf("stage.%d.alias", len(stage)-1)
							},
							Description: descriptions.Get("transform", "schema", "stage", "alias"),
						},
						"input": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: descriptions.Get("transform", "schema", "stage", "input"),
						},
						"pipeline": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: descriptions.Get("transform", "schema", "stage", "pipeline"),
						},
						"output_stage": {
							Type:        schema.TypeBool,
							Default:     false,
							Optional:    true,
							Description: descriptions.Get("transform", "schema", "stage", "output_stage"),
						},
					},
				},
			},
			"opal_version": opalVersionSchema(), // for building inputQuery (MultiStageQueryInput!)
			"inputs": { // for building inputQuery (MultiStageQueryInput!)
				Type:             schema.TypeMap,
				Required:         true,
				ValidateDiagFunc: validateMapValues(validateOID()),
				Description:      descriptions.Get("transform", "schema", "inputs"),
			},
			"rule_template": { // MonitorV2RuleTemplateInput
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: descriptions.Get("monitorv2", "schema", "rule_template", "description"),
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"anomaly": { // MonitorV2AnomalyRuleTemplateInput
							Type:        schema.TypeList,
							Optional:    true,
							MaxItems:    1,
							Description: descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "description"),
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"computation_window": { // Duration
										Type:             schema.TypeString,
										Optional:         true,
										Computed:         true,
										ValidateDiagFunc: validateTimeDuration,
										DiffSuppressFunc: diffSuppressDuration,
										Description:      descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "computation_window"),
									},
									"value_column_name": { // String!
										Type:        schema.TypeString,
										Required:    true,
										Description: descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "value_column_name"),
									},
									"compare_fn": { // MonitorV2BoundComparisonFunction!
										Type:             schema.TypeString,
										Required:         true,
										ValidateDiagFunc: validateEnums(gql.AllMonitorV2BoundComparisonFunctions),
										DiffSuppressFunc: diffSuppressEnums,
										Description:      descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "compare_fn"),
									},
									"num_standard_deviations": { // @deprecated in GQL: use basic_algorithm.num_standard_deviations
										Type:        schema.TypeInt,
										Optional:    true,
										Computed:    true,
										Deprecated:  "Set num_standard_deviations inside the basic_algorithm block instead. This field will be removed in a future version.",
										Description: descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "num_standard_deviations"),
										DiffSuppressFunc: func(k, old, new string, d *schema.ResourceData) bool {
											// Suppress when basic_algorithm.num_standard_deviations carries the
											// same value so that migrating from the deprecated top-level field
											// to the nested block produces no spurious plan changes.
											nested, _ := d.Get("rule_template.0.anomaly.0.basic_algorithm.0.num_standard_deviations").(int)
											oldVal := 0
											fmt.Sscanf(old, "%d", &oldVal)
											return nested != 0 && nested == oldVal
										},
									},
									"basic_algorithm": { // MonitorV2BasicAlgorithmInput
										Type:          schema.TypeList,
										Optional:      true,
										Computed:      true,
										MaxItems:      1,
										Description:   descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "basic_algorithm"),
										ConflictsWith: []string{"rule_template.0.anomaly.0.seasonal_algorithm"},
										Elem: &schema.Resource{
											Schema: map[string]*schema.Schema{
												"num_standard_deviations": { // Int64!
													Type:        schema.TypeInt,
													Optional:    true,
													Computed:    true,
													Description: descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "num_standard_deviations"),
												},
											},
										},
									},
									"seasonal_algorithm": { // MonitorV2SeasonalAlgorithmInput
										Type:          schema.TypeList,
										Optional:      true,
										MaxItems:      1,
										ConflictsWith: []string{"rule_template.0.anomaly.0.basic_algorithm"},
										Description:   descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "seasonal_algorithm"),
										Elem: &schema.Resource{
											Schema: map[string]*schema.Schema{
												"sensitivity": { // MonitorV2AnomalySeasonalSensitivity
													Type:             schema.TypeString,
													Optional:         true,
													ValidateDiagFunc: validateEnums(gql.AllMonitorV2AnomalySeasonalSensitivities),
													DiffSuppressFunc: diffSuppressEnums,
													Description:      descriptions.Get("monitorv2", "schema", "rule_template", "anomaly", "sensitivity"),
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			"no_data_rules": { //  [MonitorV2NoDataRuleInput!]
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: descriptions.Get("monitorv2", "schema", "no_data_rules", "description"),
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"expiration": { // Duration
							Type:             schema.TypeString,
							Optional:         true,
							DiffSuppressFunc: diffSuppressTimeDurationZeroDistinctFromEmpty,
							ValidateDiagFunc: validateTimeDuration,
							Description:      descriptions.Get("monitorv2", "schema", "no_data_rules", "expiration"),
						},
						"threshold": { // MonitorV2ThresholdRuleInput
							Type:        schema.TypeList,
							Optional:    true,
							MaxItems:    1,
							Description: descriptions.Get("monitorv2", "schema", "no_data_rules", "threshold", "description"),
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"compare_values": { // [MonitorV2ComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        monitorV2ComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "compare_values"),
									},
									"value_column_name": { // String!
										Type:        schema.TypeString,
										Required:    true,
										Description: descriptions.Get("monitorv2", "schema", "no_data_rules", "threshold", "value_column_name"),
									},
									"aggregation": { // MonitorV2ValueAggregation!
										Type:             schema.TypeString,
										Required:         true,
										ValidateDiagFunc: validateMonitorV2ValueAggregation,
										Description:      descriptions.Get("monitorv2", "schema", "no_data_rules", "threshold", "aggregation"),
									},
									"compare_groups": { // [MonitorV2ColumnComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        monitorV2ColumnComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "compare_groups"),
									},
								},
							},
						},
						"anomaly": { // MonitorV2AnomalyRuleInput
							Type:        schema.TypeList,
							Optional:    true,
							MaxItems:    1,
							Description: descriptions.Get("monitorv2", "schema", "rules", "anomaly", "description"),
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"compare_percentage": { // Int64
										Type:        schema.TypeInt,
										Optional:    true,
										Description: descriptions.Get("monitorv2", "schema", "rules", "anomaly", "compare_percentage"),
									},
									"compare_groups": { // [MonitorV2ColumnComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        monitorV2ColumnComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "compare_groups"),
									},
								},
							},
						},
					},
				},
			},
			"rules": { // [MonitorV2RuleInput!]!
				Type:        schema.TypeList,
				Optional:    true,
				Description: descriptions.Get("monitorv2", "schema", "rules", "description"),
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"level": { // MonitorV2AlarmLevel!
							Type:     schema.TypeString,
							Required: true,
							// To create a NoData rule, must use no_data_rules block instead
							ValidateDiagFunc: validateEnums(sliceExclude(gql.AllMonitorV2AlarmLevels, gql.MonitorV2AlarmLevelNodata)),
							Description:      descriptions.Get("monitorv2", "schema", "rules", "level"),
						},
						"count": { // MonitorV2CountRuleInput
							Type:        schema.TypeList,
							Optional:    true,
							MaxItems:    1,
							Description: descriptions.Get("monitorv2", "schema", "rules", "count"),
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"compare_values": { // [MonitorV2ComparisonInput!]!
										Type:        schema.TypeList,
										Required:    true,
										MinItems:    1,
										Description: descriptions.Get("monitorv2", "schema", "compare_values"),
										Elem:        monitorV2ComparisonResource(),
									},
									"compare_groups": { // [MonitorV2ColumnComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Description: descriptions.Get("monitorv2", "schema", "compare_groups"),
										Elem:        monitorV2ColumnComparisonResource(),
									},
								},
							},
						},
						"threshold": { // MonitorV2ThresholdRuleInput
							Type:        schema.TypeList,
							Optional:    true,
							MaxItems:    1,
							Description: descriptions.Get("monitorv2", "schema", "rules", "threshold", "description"),
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"compare_values": { // [MonitorV2ComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        monitorV2ComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "compare_values"),
									},
									"value_column_name": { // String!
										Type:        schema.TypeString,
										Required:    true,
										Description: descriptions.Get("monitorv2", "schema", "rules", "threshold", "value_column_name"),
									},
									"aggregation": { // MonitorV2ValueAggregation!
										Type:             schema.TypeString,
										Required:         true,
										ValidateDiagFunc: validateMonitorV2ValueAggregation,
										Description:      descriptions.Get("monitorv2", "schema", "rules", "threshold", "aggregation"),
									},
									"compare_groups": { // [MonitorV2ColumnComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        monitorV2ColumnComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "compare_groups"),
									},
								},
							},
						},
						"promote": { // MonitorV2PromoteRuleInput
							Type:        schema.TypeList,
							Optional:    true,
							MaxItems:    1,
							Description: descriptions.Get("monitorv2", "schema", "rules", "promote"),
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"compare_columns": { // [MonitorV2ColumnComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        monitorV2ColumnComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "column_comparison", "description"),
									},
								},
							},
						},
						"anomaly": { // MonitorV2AnomalyRuleInput
							Type:        schema.TypeList,
							Optional:    true,
							MaxItems:    1,
							Description: descriptions.Get("monitorv2", "schema", "rules", "anomaly", "description"),
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"compare_percentage": { // Int64
										Type:        schema.TypeInt,
										Optional:    true,
										Description: descriptions.Get("monitorv2", "schema", "rules", "anomaly", "compare_percentage"),
									},
									"compare_groups": { // [MonitorV2ColumnComparisonInput!]
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        monitorV2ColumnComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "compare_groups"),
									},
								},
							},
						},
					},
				},
			},
			"lookback_time": { // Duration
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validateTimeDuration,
				DiffSuppressFunc: diffSuppressDuration, // Since this is optional:true and nullable:false in gmodelgen, null and "0" are the same
				Description:      descriptions.Get("monitorv2", "schema", "lookback_time"),
			},
			"data_stabilization_delay": { // Duration
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validateTimeDuration,
				DiffSuppressFunc: diffSuppressTimeDurationZeroDistinctFromEmpty,
				Description:      descriptions.Get("monitorv2", "schema", "data_stabilization_delay"),
			},
			// The terraform sdk is unable to distinguish between an explicit 0 and an unset value,
			// which is relevant here since unset means use the default (100 at time of writing),
			// while 0 means "no limit". So we'll use -1 to indicate unset/null as a workaround.
			// Should be mostly transparent to the user (may see -1 in terraform plan when changing
			// from unset to some value or vice versa).
			"max_alerts_per_hour": { //Int64
				Type:        schema.TypeInt,
				Optional:    true,
				Description: descriptions.Get("monitorv2", "schema", "max_alerts_per_hour"),
				Default:     -1,
			},
			"groupings": { // [MonitorV2ColumnInput!]
				Type:        schema.TypeList,
				Optional:    true,
				Elem:        monitorV2ColumnResource(),
				Description: descriptions.Get("monitorv2", "schema", "groupings"),
			},
			"service_bindings": { // [MonitorV2ServiceBindingInput!]
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1, // backend supports at most one today; list kept for forward-compat
				Elem:        monitorV2ServiceBindingDimensionResource(),
				Description: descriptions.Get("monitorv2", "schema", "service_bindings", "description"),
			},
			"scheduling": { // MonitorV2SchedulingInput (required *only* for TF)
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: descriptions.Get("monitorv2", "schema", "scheduling", "description"),
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"transform": { // MonitorV2TransformScheduleInput
							Type:          schema.TypeList,
							Optional:      true,
							MaxItems:      1,
							Description:   descriptions.Get("monitorv2", "schema", "scheduling", "transform", "description"),
							ConflictsWith: []string{"scheduling.0.scheduled", "scheduling.0.interval"},
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"freshness_goal": { // Duration!
										Type:             schema.TypeString,
										Required:         true,
										ValidateDiagFunc: validateTimeDuration,
										DiffSuppressFunc: diffSuppressTimeDurationZeroDistinctFromEmpty,
										Description:      descriptions.Get("monitorv2", "schema", "scheduling", "transform", "freshness_goal"),
									},
								},
							},
						},
						"interval": { // MonitorV2IntervalScheduleInput
							Type:          schema.TypeList,
							Deprecated:    descriptions.Get("monitorv2", "schema", "scheduling", "interval", "deprecation"),
							Optional:      true,
							MaxItems:      1,
							Description:   descriptions.Get("monitorv2", "schema", "scheduling", "interval", "description"),
							ConflictsWith: []string{"scheduling.0.transform", "scheduling.0.scheduled"},
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"interval": { // Duration!
										Type:             schema.TypeString,
										Required:         true,
										ValidateDiagFunc: validateTimeDuration,
										DiffSuppressFunc: diffSuppressTimeDurationZeroDistinctFromEmpty,
										Description:      descriptions.Get("monitorv2", "schema", "scheduling", "interval", "interval"),
									},
									"randomize": { // Duration!
										Type:             schema.TypeString,
										Required:         true,
										ValidateDiagFunc: validateTimeDuration,
										DiffSuppressFunc: diffSuppressTimeDurationZeroDistinctFromEmpty,
										Description:      descriptions.Get("monitorv2", "schema", "scheduling", "interval", "randomize"),
									},
								},
							},
						},
						"scheduled": { // MonitorV2CronScheduleInput
							Type:          schema.TypeList,
							Optional:      true,
							MaxItems:      1,
							Description:   descriptions.Get("monitorv2", "schema", "scheduling", "scheduled", "description"),
							ConflictsWith: []string{"scheduling.0.transform", "scheduling.0.interval"},
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"raw_cron": { // String
										Type:        schema.TypeString,
										Optional:    true,
										Description: descriptions.Get("monitorv2", "schema", "scheduling", "scheduled", "raw_cron"),
									},
									"timezone": { // String!
										Type:             schema.TypeString,
										Required:         true,
										ValidateDiagFunc: validateStringIsTimezone,
										Description:      descriptions.Get("monitorv2", "schema", "scheduling", "scheduled", "timezone"),
									},
									"alarm_mode": { // MonitorV2AlarmMode
										// No Default and not Computed: the backend rejects an
										// explicit alarmMode for tenants without the feature
										// flag, so we only send a value when the user sets one
										// (see newMonitorV2ScheduledScheduleInput).
										Type:             schema.TypeString,
										Optional:         true,
										ValidateDiagFunc: validateEnums(gql.AllMonitorV2AlarmModes),
										DiffSuppressFunc: diffSuppressEnums,
										Description:      descriptions.Get("monitorv2", "schema", "scheduling", "scheduled", "alarm_mode"),
									},
								},
							},
						},
					},
				},
			},
			"custom_variables": { // JsonObject
				Type:             schema.TypeString,
				ValidateDiagFunc: validateStringIsJSON,
				DiffSuppressFunc: diffSuppressJSON,
				Optional:         true,
			},
			// end of fields of MonitorV2DefinitionInput
			// the following field describes how monitorv2 is connected to shared actions.
			"actions": { // [MonitorV2ActionRuleInput]
				Type:        schema.TypeList,
				Optional:    true,
				Elem:        monitorV2ActionRuleResource(),
				Description: descriptions.Get("monitorv2", "schema", "actions", "description"),
			},
			"object_tags": objectTagsSchemaFieldOptionalNoConflict(),
			// the following fields are those that aren't given as input to CU ops, but can be read by R ops.
			"oid": { // ObjectId!
				Type:     schema.TypeString,
				Computed: true,
			},
		},
	}
}

// monitorV2ActionRuleResource is the schema of one entry of `actions`, shared with
// observe_composite_monitor.
func monitorV2ActionRuleResource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"oid": { // ObjectId
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validateOID(oid.TypeMonitorV2Action),
				Description:      descriptions.Get("monitorv2", "schema", "actions", "oid"),
				// exactly one of `oid` or `action` is allowed, but can't specify that here
				// due to Terraform limitations since `actions` is a list (without MaxItems=1)
			},
			"action": {
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: descriptions.Get("monitorv2", "schema", "actions", "action"),
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						// fields of MonitorV2ActionInput
						"type": { // MonitorV2ActionType!
							Type:             schema.TypeString,
							ValidateDiagFunc: validateEnums(gql.AllMonitorV2ActionTypes),
							Required:         true,
						},
						"email": { // MonitorV2EmailDestinationInput
							Type:     schema.TypeList,
							MaxItems: 1,
							Optional: true,
							// note: ExactlyOneOf doesn't work because it cannot be referenced through
							// `actions` which is not a MaxItems=1 configuration.
							//ExactlyOneOf: []string{"actions.0.action.0.email", "actions.0.action.0.webhook"},
							Elem: monitorV2EmailActionInput(),
						},
						"webhook": { // MonitorV2WebhookDestinationInput
							Type:     schema.TypeList,
							MaxItems: 1,
							Optional: true,
							//ExactlyOneOf: []string{"actions.0.action.0.email", "actions.0.action.0.webhook"},
							Elem: monitorV2WebhookActionInput(),
						},
						"description": { // String
							Type:     schema.TypeString,
							Optional: true,
						},
					},
				},
			},
			"levels": { // [MonitorV2AlarmLevel!]
				Type:     schema.TypeList,
				Optional: true,
				Elem: &schema.Schema{
					Type:             schema.TypeString,
					ValidateDiagFunc: validateEnums(gql.AllMonitorV2AlarmLevels),
				},
				Description: descriptions.Get("monitorv2", "schema", "actions", "levels"),
			},
			"conditions": { // MonitorV2ComparisonExpression
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: descriptions.Get("monitorv2", "schema", "actions", "conditions", "description"),
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						// note: subExpressions will be interesting to support. The UI currently does
						// not support it, so we don't here either.
						// When we add support for sub_expressions, it compare_terms will be ExactlyOneOf with that.
						"compare_terms": { // [MonitorV2ComparisonTerm!]
							Type:     schema.TypeList,
							Required: true,
							MinItems: 1,
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"comparison": { // [MonitorV2Comparison!]!
										Type:        schema.TypeList,
										Required:    true,
										MinItems:    1,
										Elem:        monitorV2ComparisonResource(),
										Description: descriptions.Get("monitorv2", "schema", "actions", "conditions", "compare_terms", "comparison"),
									},
									"column": { // [MonitorV2Column!]!
										Type:        schema.TypeList,
										Required:    true,
										MinItems:    1,
										Elem:        monitorV2ColumnResource(),
										Description: descriptions.Get("monitorv2", "schema", "actions", "conditions", "compare_terms", "column"),
									},
								},
							},
						},
						"operator": { // MonitorV2BooleanOperator!
							Type:             schema.TypeString,
							Optional:         true,
							Default:          toSnake(string(gql.MonitorV2BooleanOperatorAnd)),
							ValidateDiagFunc: validateEnums(gql.AllMonitorV2BooleanOperators),
							Description:      descriptions.Get("monitorv2", "schema", "actions", "conditions", "operator"),
						},
					},
				},
			},
			"send_end_notifications": { // Boolean
				Type:        schema.TypeBool,
				Optional:    true,
				Description: descriptions.Get("monitorv2", "schema", "actions", "send_end_notifications"),
			},
			"send_reminders_interval": { // Duration
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validateTimeDuration,
				DiffSuppressFunc: diffSuppressTimeDurationZeroDistinctFromEmpty,
				Description:      descriptions.Get("monitorv2", "schema", "actions", "send_reminders_interval"),
			},
		},
	}
}

func monitorV2ComparisonResource() *schema.Resource {
	return &schema.Resource{ // MonitorV2Comparison
		Schema: map[string]*schema.Schema{
			"compare_fn": { // MonitorV2ComparisonFunction!
				Type:             schema.TypeString,
				Required:         true,
				ValidateDiagFunc: validateEnums(gql.AllMonitorV2ComparisonFunctions),
				Description:      descriptions.Get("monitorv2", "schema", "comparison", "compare_fn"),
			},
			"value_int64": { // Int64
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Elem:        &schema.Schema{Type: schema.TypeInt},
				Description: descriptions.Get("monitorv2", "schema", "comparison", "value_int64"),
			},
			"value_float64": { // Float
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Elem:        &schema.Schema{Type: schema.TypeFloat},
				Description: descriptions.Get("monitorv2", "schema", "comparison", "value_float64"),
			},
			"value_bool": { // Boolean
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Elem:        &schema.Schema{Type: schema.TypeBool},
				Description: descriptions.Get("monitorv2", "schema", "comparison", "value_bool"),
			},
			"value_string": { // String
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: descriptions.Get("monitorv2", "schema", "comparison", "value_string"),
			},
			"value_duration": { // String
				Type:     schema.TypeList,
				Optional: true,
				MaxItems: 1,
				Elem: &schema.Schema{
					Type:             schema.TypeString,
					ValidateDiagFunc: validateTimeDuration,
					DiffSuppressFunc: diffSuppressTimeDurationZeroDistinctFromEmpty,
				},
				Description: descriptions.Get("monitorv2", "schema", "comparison", "value_duration"),
			},
			"value_timestamp": { // Time
				Type:     schema.TypeList,
				Optional: true,
				MaxItems: 1,
				Elem: &schema.Schema{
					Type:             schema.TypeString,
					ValidateDiagFunc: validateTimestamp,
				},
				Description: descriptions.Get("monitorv2", "schema", "comparison", "value_timestamp"),
			},
		},
	}
}

func monitorV2ColumnPathResource() *schema.Resource {
	return &schema.Resource{ // MonitorV2ColumnPathInput
		Schema: map[string]*schema.Schema{
			"name": { // String!
				Type:        schema.TypeString,
				Required:    true,
				Description: descriptions.Get("monitorv2", "schema", "column_path", "name"),
			},
			"path": { // String
				Type:        schema.TypeString,
				Optional:    true,
				Description: descriptions.Get("monitorv2", "schema", "column_path", "path"),
			},
		},
	}
}

func monitorV2LinkColumnResource() *schema.Resource {
	return &schema.Resource{ // MonitorV2LinkColumnInput
		Schema: map[string]*schema.Schema{
			"name": { // String!
				Type:        schema.TypeString,
				Required:    true,
				Description: descriptions.Get("monitorv2", "schema", "link_column", "name"),
			},
		},
	}
}

func monitorV2ColumnResource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"link_column": { // MonitorV2LinkColumnInput
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Elem:        monitorV2LinkColumnResource(),
				Description: descriptions.Get("monitorv2", "schema", "link_column", "description"),
			},
			"column_path": { // MonitorV2ColumnPathInput
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Elem:        monitorV2ColumnPathResource(),
				Description: descriptions.Get("monitorv2", "schema", "column_path", "description"),
			},
			"correlation_tag": { // MonitorV2CorrelationTagInput
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Elem:        monitorV2CorrelationTagResource(),
				Description: descriptions.Get("monitorv2", "schema", "correlation_tag", "description"),
			},
		},
	}
}

func monitorV2CorrelationTagResource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"tag": { // String!
				Type:        schema.TypeString,
				Required:    true,
				Description: descriptions.Get("monitorv2", "schema", "correlation_tag", "tag"),
			},
		},
	}
}

func monitorV2ServiceBindingValueResource() *schema.Resource {
	return &schema.Resource{ // MonitorV2ServiceBindingValueInput
		Schema: map[string]*schema.Schema{
			"value": { // String
				Type:        schema.TypeString,
				Optional:    true,
				Description: descriptions.Get("monitorv2", "schema", "service_bindings", "value"),
			},
			"match_mode": { // MonitorV2ServiceBindingMatchMode
				Type:             schema.TypeString,
				Optional:         true,
				Default:          toSnake(string(gql.MonitorV2ServiceBindingMatchModeExact)),
				ValidateDiagFunc: validateEnums(gql.AllMonitorV2ServiceBindingMatchModes),
				DiffSuppressFunc: diffSuppressEnums,
				Description:      descriptions.Get("monitorv2", "schema", "service_bindings", "match_mode"),
			},
		},
	}
}

func monitorV2ServiceBindingDimensionResource() *schema.Resource {
	return &schema.Resource{ // MonitorV2ServiceBindingValueInput!
		Schema: map[string]*schema.Schema{
			"service_name": { // MonitorV2ServiceBindingValueInput!
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				MaxItems:    1,
				Elem:        monitorV2ServiceBindingValueResource(),
				Description: descriptions.Get("monitorv2", "schema", "service_bindings", "service_name"),
			},
			"environment": { // MonitorV2ServiceBindingValueInput!
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				MaxItems:    1,
				Elem:        monitorV2ServiceBindingValueResource(),
				Description: descriptions.Get("monitorv2", "schema", "service_bindings", "environment"),
			},
			"service_namespace": { // MonitorV2ServiceBindingValueInput!
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				MaxItems:    1,
				Elem:        monitorV2ServiceBindingValueResource(),
				Description: descriptions.Get("monitorv2", "schema", "service_bindings", "service_namespace"),
			},
		},
	}
}

func monitorV2ColumnComparisonResource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"compare_values": { // [MonitorV2ComparisonInput!]!
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				Elem:        monitorV2ComparisonResource(),
				Description: descriptions.Get("monitorv2", "schema", "compare_values"),
			},
			"column": { // MonitorV2ColumnInput!
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				MaxItems:    1,
				Elem:        monitorV2ColumnResource(),
				Description: descriptions.Get("monitorv2", "schema", "column", "description"),
			},
		},
	}
}

func resourceMonitorV2Create(ctx context.Context, data *schema.ResourceData, meta interface{}) (diags diag.Diagnostics) {
	client := meta.(*observe.Client)

	input, diags := newMonitorV2Input(data, clientDefaultOpalVersion(client))
	if diags.HasError() {
		return diags
	}

	actions, diags := newMonitorV2ActionAndRelationInputs(data)
	if diags.HasError() {
		return diags
	}

	wid, err := client.ResolveWorkspaceID(ctx, maybeString(data.GetOk("workspace")))
	if err != nil {
		return diag.FromErr(err)
	}

	result, err := client.SaveMonitorV2WithActions(ctx, wid, nil, input, actions)
	if err != nil {
		return diag.Errorf("failed to create monitor: %s", err.Error())
	}

	data.SetId(result.Id)
	return append(diags, resourceMonitorV2Read(ctx, data, meta)...)
}

func resourceMonitorV2Update(ctx context.Context, data *schema.ResourceData, meta interface{}) (diags diag.Diagnostics) {
	client := meta.(*observe.Client)

	input, diags := newMonitorV2Input(data, clientDefaultOpalVersion(client))
	if diags.HasError() {
		return diags
	}

	actions, diags := newMonitorV2ActionAndRelationInputs(data)
	if diags.HasError() {
		return diags
	}

	// TODO: do we require workspace here?
	wid, err := client.ResolveWorkspaceID(ctx, maybeString(data.GetOk("workspace")))
	if err != nil {
		return diag.FromErr(err)
	}
	mid := data.Id()

	_, err = client.SaveMonitorV2WithActions(ctx, wid, &mid, input, actions)
	if err != nil {
		if gql.HasErrorCode(err, "NOT_FOUND") {
			diags = resourceMonitorV2Create(ctx, data, meta)
			if diags.HasError() {
				return diags
			}
			return nil
		}
		return diag.Errorf("failed to update monitor: %s", err.Error())
	}

	return append(diags, resourceMonitorV2Read(ctx, data, meta)...)
}

func resourceMonitorV2Read(ctx context.Context, data *schema.ResourceData, meta interface{}) (diags diag.Diagnostics) {
	client := meta.(*observe.Client)

	monitor, err := client.GetMonitorV2(ctx, data.Id())
	if err != nil {
		if gql.HasErrorCode(err, "NOT_FOUND") {
			data.SetId("")
			return nil
		}
		return diag.Errorf("failed to read monitorv2: %s", err.Error())
	}

	return resourceMonitorV2ToResourceData(ctx, monitor, data, client)
}

// resourceMonitorV2ToResourceData also records the deprecated workspace attribute.
// The data source intentionally leaves workspace null so it is omitted from
// `terraform show` output, which the Observe export-to-Terraform flow renders
// into resource HCL.
func resourceMonitorV2ToResourceData(ctx context.Context, monitor *gql.MonitorV2, data *schema.ResourceData, client *observe.Client) (diags diag.Diagnostics) {
	if err := data.Set("workspace", oid.WorkspaceOid(monitor.WorkspaceId).String()); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}
	return append(diags, monitorV2ToResourceData(ctx, monitor, data, client, false)...)
}

// monitorV2AiSreLimitsToResourceData writes unset limits as no trigger levels,
// 0 and "", the same as a config that leaves them out. It writes an empty
// trigger level list as "no_level".
func monitorV2AiSreLimitsToResourceData(monitor *gql.MonitorV2, data *schema.ResourceData) (diags diag.Diagnostics) {
	triggerLevels := make([]string, 0, len(monitor.AiSreTriggerLevels))
	for _, level := range monitor.AiSreTriggerLevels {
		triggerLevels = append(triggerLevels, toSnake(string(level)))
	}
	if monitor.AiSreTriggerLevels != nil && len(monitor.AiSreTriggerLevels) == 0 {
		triggerLevels = []string{monitorV2AiSreNoTriggerLevel}
	}
	if err := data.Set("ai_sre_trigger_levels", triggerLevels); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	maxInvestigations := 0
	if monitor.AiSreMaxInvestigationsPerMonitor != nil {
		maxInvestigations = int(*monitor.AiSreMaxInvestigationsPerMonitor)
	}
	if err := data.Set("ai_sre_max_investigations_per_monitor", maxInvestigations); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	investigationWindow := ""
	if monitor.AiSreInvestigationWindowSeconds != nil {
		investigationWindow = (time.Duration(*monitor.AiSreInvestigationWindowSeconds) * time.Second).String()
	}
	if err := data.Set("ai_sre_investigation_window", investigationWindow); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}
	return diags
}

func resourceMonitorV2Delete(ctx context.Context, data *schema.ResourceData, meta interface{}) (diags diag.Diagnostics) {
	client := meta.(*observe.Client)
	if err := client.DeleteMonitorV2(ctx, data.Id()); err != nil {
		return diag.Errorf("failed to delete monitor: %s", err.Error())
	}
	return diags
}

// dedentPipelines controls whether stage pipeline text is dedented as it's
// written into state. Only the monitor v2 data source passes true, to guard
// against a terraform show quirk that mismatches the indentation of a
// pipeline's lines; see dedentPipeline. The monitor v2 resource passes false
// to leave its own Read path unchanged.
func monitorV2ToResourceData(ctx context.Context, monitor *gql.MonitorV2, data *schema.ResourceData, client *observe.Client, dedentPipelines bool) (diags diag.Diagnostics) {
	if err := data.Set("name", monitor.Name); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	if err := data.Set("icon_url", monitor.IconUrl); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	if err := data.Set("description", monitor.Description); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	if err := data.Set("disabled", monitor.Disabled); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	aiTriagingMode := gql.MonitorV2AiTriagingModeNone
	if monitor.AiTriagingMode != nil {
		aiTriagingMode = *monitor.AiTriagingMode
	}
	if err := data.Set("ai_triaging_mode", toSnake(string(aiTriagingMode))); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	diags = append(diags, monitorV2AiSreLimitsToResourceData(monitor, data)...)

	// monitor_v2 has no deprecated entity_tags field, so tagDiags is always empty
	// today; kept in the usual shape in case that changes.
	if tagDiags, err := setObjectTagsFromAPI(data, monitor.ObjectTags); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	} else {
		diags = append(diags, tagDiags...)
	}

	if err := data.Set("oid", monitor.Oid().String()); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	if err := data.Set("rule_kind", toSnake(string(monitor.GetRuleKind()))); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	if err := setOpalVersion(data, monitor.Definition.InputQuery.OpalVersion); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}
	_, queryDiags := flattenAndSetQuery(data, monitor.Definition.InputQuery.Stages, monitor.Definition.InputQuery.OutputStage, dedentPipelines)
	diags = append(diags, queryDiags...)

	if monitor.Definition.RuleTemplate != nil && monitor.Definition.RuleTemplate.Anomaly != nil {
		if err := data.Set("rule_template", monitorV2FlattenRuleTemplate(*monitor.Definition.RuleTemplate)); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	if monitor.Definition.NoDataRules != nil {
		if err := data.Set("no_data_rules", monitorV2FlattenNoDataRules(monitor.Definition.NoDataRules)); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	if err := data.Set("rules", monitorV2FlattenRules(monitor.Definition.Rules)); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	if err := data.Set("lookback_time", monitor.Definition.LookbackTime.String()); err != nil {
		diags = append(diags, diag.FromErr(err)...)
	}

	if monitor.Definition.DataStabilizationDelay != nil {
		if err := data.Set("data_stabilization_delay", monitor.Definition.DataStabilizationDelay.String()); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	if monitor.Definition.MaxAlertsPerHour != nil {
		if err := data.Set("max_alerts_per_hour", monitor.Definition.MaxAlertsPerHour); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	} else {
		// -1 is a sentinel value to indicate null, see comments above for max_alerts_per_hour
		if err := data.Set("max_alerts_per_hour", -1); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	if monitor.Definition.Groupings != nil {
		if err := data.Set("groupings", monitorV2FlattenGroupings(monitor.Definition.Groupings)); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	if monitor.Definition.ServiceBindings != nil {
		if err := data.Set("service_bindings", monitorV2FlattenServiceBindings(monitor.Definition.ServiceBindings)); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	if monitor.Definition.Scheduling != nil {
		if err := data.Set("scheduling", monitorV2FlattenScheduling(*monitor.Definition.Scheduling)); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	if monitor.Definition.CustomVariables != nil {
		data.Set("custom_variables", monitor.Definition.CustomVariables.String())
	}

	if len(monitor.ActionRules) > 0 {
		priorActions, _ := data.Get("actions").([]interface{})
		if err := data.Set("actions", monitorV2FlattenActionRules(ctx, client, monitor.ActionRules, priorActions)); err != nil {
			diags = append(diags, diag.FromErr(err)...)
		}
	}

	return diags
}

func monitorV2FlattenNoDataRules(gqlNoDataRules []gql.MonitorV2NoDataRule) []interface{} {
	var noDataRules []interface{}
	for _, gqlNoDataRule := range gqlNoDataRules {
		noDataRules = append(noDataRules, monitorV2FlattenNoDataRule(gqlNoDataRule))
	}
	return noDataRules
}

func monitorV2FlattenNoDataRule(gqlNoDataRule gql.MonitorV2NoDataRule) interface{} {
	noDataRule := map[string]interface{}{}
	if gqlNoDataRule.Expiration != nil {
		noDataRule["expiration"] = gqlNoDataRule.Expiration.String()
	}
	if gqlNoDataRule.Threshold != nil {
		noDataRule["threshold"] = monitorV2FlattenThresholdRule(*gqlNoDataRule.Threshold)
	}
	if gqlNoDataRule.Anomaly != nil {
		noDataRule["anomaly"] = monitorV2FlattenAnomalyRule(*gqlNoDataRule.Anomaly)
	}
	return noDataRule
}

func monitorV2FlattenRules(gqlRules []gql.MonitorV2Rule) []interface{} {
	var rules []interface{}
	for _, gqlRule := range gqlRules {
		rules = append(rules, monitorV2FlattenRule(gqlRule))
	}
	return rules
}

func monitorV2FlattenRule(gqlRule gql.MonitorV2Rule) interface{} {
	rule := map[string]interface{}{
		"level": toSnake(string(gqlRule.Level)),
	}
	if gqlRule.Count != nil {
		rule["count"] = monitorV2FlattenCountRule(*gqlRule.Count)
	}
	if gqlRule.Threshold != nil {
		rule["threshold"] = monitorV2FlattenThresholdRule(*gqlRule.Threshold)
	}
	if gqlRule.Promote != nil {
		rule["promote"] = monitorV2FlattenPromoteRule(*gqlRule.Promote)
	}
	if gqlRule.Anomaly != nil {
		rule["anomaly"] = monitorV2FlattenAnomalyRule(*gqlRule.Anomaly)
	}
	return rule
}

func monitorV2FlattenActionRules(ctx context.Context, client *observe.Client, gqlActionRules []gql.MonitorV2ActionRule, prior []interface{}) []interface{} {
	// An inline action is not part of the rule, so it is read separately.
	// The API masks webhook header values, so each webhook is paired with a
	// prior one before any rule is flattened.
	inline := make([]*gql.MonitorV2Action, len(gqlActionRules))
	for i, gqlActionRule := range gqlActionRules {
		if gqlActionRule.Definition.Inline != nil && *gqlActionRule.Definition.Inline {
			if action, err := client.GetMonitorV2Action(ctx, oid.MonitorV2ActionOid(gqlActionRule.ActionID).String()); err == nil {
				inline[i] = action
			}
		}
	}
	priorWebhooks := monitorV2PairPriorWebhooks(gqlActionRules, inline, prior)
	var actionRules []interface{}
	for i, gqlActionRule := range gqlActionRules {
		actionRules = append(actionRules, monitorV2FlattenActionRule(gqlActionRule, inline[i], priorWebhooks[i]))
	}
	return actionRules
}

// monitorV2PairPriorWebhooks pairs the inline webhook actions read from the
// API with the webhook blocks of the prior actions, keyed by the index of the
// API rule. A pair is made only when the two agree on everything that is not
// masked (levels, url, method, header names and unmasked header values) and
// each is the only one that agrees with the other. Anything else gets no prior
// values, so a secret never moves to a different action.
func monitorV2PairPriorWebhooks(rules []gql.MonitorV2ActionRule, actions []*gql.MonitorV2Action, prior []interface{}) map[int][]interface{} {
	candidates := map[int][]int{}
	claims := map[int]int{}
	for i, action := range actions {
		if action == nil || action.Webhook == nil {
			continue
		}
		for j, p := range prior {
			if monitorV2WebhookAgrees(rules[i], *action.Webhook, p) {
				candidates[i] = append(candidates[i], j)
				claims[j]++
			}
		}
	}
	paired := map[int][]interface{}{}
	for i, js := range candidates {
		if len(js) != 1 || claims[js[0]] != 1 {
			continue
		}
		rule, _ := prior[js[0]].(map[string]interface{})
		act, _ := firstMap(asList(rule["action"]))
		paired[i] = asList(act["webhook"])
	}
	return paired
}

func asList(v interface{}) []interface{} {
	l, _ := v.([]interface{})
	return l
}

func monitorV2WebhookAgrees(rule gql.MonitorV2ActionRule, current gql.MonitorV2WebhookAction, prior interface{}) bool {
	priorRule, _ := prior.(map[string]interface{})
	act, _ := firstMap(asList(priorRule["action"]))
	webhook, _ := firstMap(asList(act["webhook"]))
	if webhook == nil {
		return false
	}
	var levels, priorLevels []string
	for _, l := range rule.Levels {
		levels = append(levels, toSnake(string(l)))
	}
	for _, l := range asList(priorRule["levels"]) {
		s, _ := l.(string)
		priorLevels = append(priorLevels, s)
	}
	sort.Strings(levels)
	sort.Strings(priorLevels)
	if !reflect.DeepEqual(levels, priorLevels) {
		return false
	}
	if url, _ := webhook["url"].(string); url != current.Url {
		return false
	}
	if method, _ := webhook["method"].(string); !strings.EqualFold(method, toSnake(string(current.Method))) {
		return false
	}
	priorHeaders := asList(webhook["headers"])
	if len(priorHeaders) != len(current.Headers) {
		return false
	}
	var names, priorNames []string
	for _, h := range current.Headers {
		names = append(names, strings.ToLower(h.Header))
		if h.Value != maskedSecretPlaceholder && !compositePriorHasHeader(priorHeaders, rest.MonitorActionWebhookHeader{Header: h.Header, Value: h.Value}) {
			return false
		}
	}
	for _, h := range priorHeaders {
		m, _ := h.(map[string]interface{})
		name, _ := m["header"].(string)
		priorNames = append(priorNames, strings.ToLower(name))
	}
	sort.Strings(names)
	sort.Strings(priorNames)
	return reflect.DeepEqual(names, priorNames)
}

// monitorV2FlattenActionRule flattens a rule. action is the inline action read
// for it (nil for a shared action or when the read failed) and priorWebhook
// the webhook block matched to it, or nil.
func monitorV2FlattenActionRule(gqlActionRule gql.MonitorV2ActionRule, action *gql.MonitorV2Action, priorWebhook []interface{}) interface{} {
	rules := map[string]interface{}{}

	if gqlActionRule.Definition.Inline == nil || !*gqlActionRule.Definition.Inline {
		// This is a shared action. It is assumed the monitor was created with the action id set
		// and so that's what we return in the resource.
		rules["oid"] = oid.MonitorV2ActionOid(gqlActionRule.ActionID).String()
	} else {
		actMap := map[string]any{}
		rules["action"] = []any{actMap}

		// This is an inline/private action. We don't (yet?) get everything we want to populate in the
		// response so we have to do a read to get this.
		if action == nil {
			return rules
		}

		actMap["type"] = toSnake(string(action.GetType()))

		if action.Email != nil {
			actMap["email"] = monitorV2FlattenEmailAction(*action.Email)
		}
		if action.Webhook != nil {
			actMap["webhook"] = monitorV2FlattenWebhookAction(*action.Webhook, priorWebhook)
		}
		if action.Description != nil {
			actMap["description"] = *action.Description
		}
	}

	levels := make([]interface{}, 0, len(gqlActionRule.Levels))
	for _, level := range gqlActionRule.Levels {
		levels = append(levels, toSnake(string(level)))
	}
	rules["levels"] = levels
	if gqlActionRule.SendEndNotifications != nil {
		rules["send_end_notifications"] = *gqlActionRule.SendEndNotifications
	}
	if gqlActionRule.SendRemindersInterval != nil {
		rules["send_reminders_interval"] = gqlActionRule.SendRemindersInterval.String()
	}
	if gqlActionRule.Conditions != nil && len(gqlActionRule.Conditions.CompareTerms) != 0 {
		rules["conditions"] = []any{monitorV2FlattenComparisonExpression(gqlActionRule.Conditions)}
	}
	return rules
}
func monitorV2FlattenComparisonExpression(expr *gql.MonitorV2ComparisonExpression) map[string]interface{} {
	// For now, we only support a single level expression with terms. Sub-expressions are not yet
	// supported because our UI doesn't yet support them.
	if len(expr.CompareTerms) == 0 {
		return nil
	}

	terms := make([]interface{}, len(expr.CompareTerms))

	for i, term := range expr.CompareTerms {
		terms[i] = monitorV2FlattenComparisonTerm(term)
	}

	return map[string]interface{}{
		"compare_terms": terms,
		"operator":      toSnake(string(expr.Operator)),
	}
}

func monitorV2FlattenComparisonTerm(term gql.MonitorV2ComparisonTerm) map[string]interface{} {
	return map[string]interface{}{
		"comparison": []any{monitorV2FlattenComparison(term.Comparison)},
		"column":     monitorV2FlattenColumn(term.Column),
	}
}

func monitorV2FlattenCountRule(gqlCount gql.MonitorV2CountRule) []interface{} {
	countRule := map[string]interface{}{}
	if gqlCount.CompareValues != nil {
		countRule["compare_values"] = monitorV2FlattenComparisons(gqlCount.CompareValues)
	}
	if gqlCount.CompareGroups != nil {
		countRule["compare_groups"] = monitorV2FlattenColumnComparisons(gqlCount.CompareGroups)
	}
	return []interface{}{countRule}
}

func monitorV2FlattenThresholdRule(gqlThreshold gql.MonitorV2ThresholdRule) []interface{} {
	thresholdRule := map[string]interface{}{
		"value_column_name": gqlThreshold.ValueColumnName,
		"aggregation":       toSnake(string(gqlThreshold.Aggregation)),
	}
	if gqlThreshold.CompareValues != nil {
		thresholdRule["compare_values"] = monitorV2FlattenComparisons(gqlThreshold.CompareValues)
	}
	if gqlThreshold.CompareGroups != nil {
		thresholdRule["compare_groups"] = monitorV2FlattenColumnComparisons(gqlThreshold.CompareGroups)
	}
	return []interface{}{thresholdRule}
}

func monitorV2FlattenPromoteRule(gqlPromote gql.MonitorV2PromoteRule) []interface{} {
	promoteRule := map[string]interface{}{}
	if gqlPromote.CompareColumns != nil {
		promoteRule["compare_columns"] = monitorV2FlattenColumnComparisons(gqlPromote.CompareColumns)
	}
	return []interface{}{promoteRule}
}

func resourceMonitorV2CustomizeDiff(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	if err := customizeOpalVersionDiff(ctx, d, meta); err != nil {
		return err
	}
	// When basic_algorithm is set, at least one source of num_standard_deviations
	// must be provided. The inner field is preferred; the top-level field is deprecated.
	if _, ok := d.GetOk("rule_template.0.anomaly.0.basic_algorithm"); ok {
		nested := d.Get("rule_template.0.anomaly.0.basic_algorithm.0.num_standard_deviations").(int)
		topLevel := d.Get("rule_template.0.anomaly.0.num_standard_deviations").(int)
		if nested == 0 && topLevel == 0 {
			return fmt.Errorf(
				"at least one of basic_algorithm.num_standard_deviations or " +
					"num_standard_deviations must be set; " +
					"prefer basic_algorithm.num_standard_deviations as the top-level " +
					"field is deprecated and will be removed in a future version",
			)
		}
	}
	if d.NewValueKnown("ai_sre_max_investigations_per_monitor") && d.NewValueKnown("ai_sre_investigation_window") {
		capSet := d.Get("ai_sre_max_investigations_per_monitor").(int) != 0
		windowSet := d.Get("ai_sre_investigation_window").(string) != ""
		if capSet != windowSet {
			return fmt.Errorf("ai_sre_max_investigations_per_monitor and ai_sre_investigation_window must be set together")
		}
	}
	if d.NewValueKnown("ai_sre_trigger_levels") {
		levels := d.Get("ai_sre_trigger_levels").(*schema.Set)
		if levels.Contains(monitorV2AiSreNoTriggerLevel) && levels.Len() > 1 {
			return fmt.Errorf("ai_sre_trigger_levels can't list %q with other levels", monitorV2AiSreNoTriggerLevel)
		}
	}
	return nil
}

func monitorV2FlattenAnomalyRule(gqlAnomaly gql.MonitorV2AnomalyRule) []interface{} {
	anomalyRule := map[string]interface{}{}
	if gqlAnomaly.ComparePercentage != nil {
		anomalyRule["compare_percentage"] = int(*gqlAnomaly.ComparePercentage)
	}
	if gqlAnomaly.CompareGroups != nil {
		anomalyRule["compare_groups"] = monitorV2FlattenColumnComparisons(gqlAnomaly.CompareGroups)
	}
	return []interface{}{anomalyRule}
}

func monitorV2FlattenRuleTemplate(gqlRuleTemplate gql.MonitorV2RuleTemplate) []interface{} {
	ruleTemplate := map[string]interface{}{}
	if gqlRuleTemplate.Anomaly != nil {
		ruleTemplate["anomaly"] = monitorV2FlattenAnomalyRuleTemplate(*gqlRuleTemplate.Anomaly)
	}
	return []interface{}{ruleTemplate}
}

func monitorV2FlattenAnomalyRuleTemplate(gqlTemplate gql.MonitorV2AnomalyRuleTemplate) []interface{} {
	template := map[string]interface{}{
		"value_column_name": gqlTemplate.ValueColumnName,
		"compare_fn":        toSnake(string(gqlTemplate.CompareFn)),
	}
	if gqlTemplate.ComputationWindow != nil {
		template["computation_window"] = gqlTemplate.ComputationWindow.String()
	}
	if gqlTemplate.BasicAlgorithmTyped != nil {
		nsdu := int(gqlTemplate.BasicAlgorithmTyped.NumStandardDeviations)
		template["basic_algorithm"] = []interface{}{map[string]interface{}{
			"num_standard_deviations": nsdu,
		}}
		// Populate the deprecated top-level field (Computed) so configs that
		// still reference rule_template.0.anomaly.0.num_standard_deviations don't drift.
		template["num_standard_deviations"] = nsdu
	}
	if gqlTemplate.SeasonalAlgorithm != nil {
		seasonal := map[string]interface{}{
			"sensitivity": "",
		}
		if gqlTemplate.SeasonalAlgorithm.Sensitivity != nil {
			seasonal["sensitivity"] = toSnake(string(*gqlTemplate.SeasonalAlgorithm.Sensitivity))
		}
		template["seasonal_algorithm"] = []interface{}{seasonal}
	}
	return []interface{}{template}
}

func monitorV2FlattenColumnComparisons(gqlColumnComparisons []gql.MonitorV2ColumnComparison) []interface{} {
	columnComparisons := []interface{}{}
	for _, gqlColumnComparison := range gqlColumnComparisons {
		columnComparisons = append(columnComparisons, monitorV2FlattenColumnComparison(gqlColumnComparison))
	}
	return columnComparisons
}

func monitorV2FlattenColumnComparison(gqlColumnComparison gql.MonitorV2ColumnComparison) interface{} {
	columnComparison := map[string]interface{}{
		"column": monitorV2FlattenColumn(gqlColumnComparison.Column),
	}
	if gqlColumnComparison.CompareValues != nil {
		columnComparison["compare_values"] = monitorV2FlattenComparisons(gqlColumnComparison.CompareValues)
	}
	return columnComparison
}

func monitorV2FlattenColumn(gqlColumn gql.MonitorV2Column) []interface{} {
	column := map[string]interface{}{}
	if gqlColumn.LinkColumn != nil {
		column["link_column"] = monitorV2FlattenLinkColumn(*gqlColumn.LinkColumn)
	}
	if gqlColumn.ColumnPath != nil {
		column["column_path"] = monitorV2FlattenColumnPath(*gqlColumn.ColumnPath)
	}
	if gqlColumn.CorrelationTag != nil {
		column["correlation_tag"] = monitorV2FlattenCorrelationTag(*gqlColumn.CorrelationTag)
	}
	return []interface{}{column}
}

func monitorV2FlattenCorrelationTag(gqlCorrelationTag gql.MonitorV2CorrelationTag) []interface{} {
	return []interface{}{map[string]interface{}{"tag": gqlCorrelationTag.Tag}}
}

func monitorV2FlattenComparisons(gqlComparisons []gql.MonitorV2Comparison) []interface{} {
	comparisons := []interface{}{}
	for _, gqlComparison := range gqlComparisons {
		comparisons = append(comparisons, monitorV2FlattenComparison(gqlComparison))
	}
	return comparisons
}

func monitorV2FlattenComparison(gqlComparison gql.MonitorV2Comparison) interface{} {
	comparison := map[string]interface{}{
		"compare_fn": toSnake(string(gqlComparison.CompareFn)),
	}
	monitorV2FlattenPrimitiveValue(gqlComparison.CompareValue, comparison)
	return comparison
}

func monitorV2FlattenPrimitiveValue(gqlPrimitiveValue gql.PrimitiveValue, primitiveValue map[string]interface{}) {
	// Explicitly clear all value types so that terraform state doesn't retain
	// stale values from a previously active type (e.g. switching from value_int64 to value_string).
	primitiveValue["value_bool"] = []interface{}{}
	primitiveValue["value_int64"] = []interface{}{}
	primitiveValue["value_float64"] = []interface{}{}
	primitiveValue["value_string"] = []interface{}{}
	primitiveValue["value_timestamp"] = []interface{}{}
	primitiveValue["value_duration"] = []interface{}{}

	if gqlPrimitiveValue.Bool != nil {
		primitiveValue["value_bool"] = []interface{}{*gqlPrimitiveValue.Bool}
	}
	if gqlPrimitiveValue.Int64 != nil {
		primitiveValue["value_int64"] = []interface{}{int(*gqlPrimitiveValue.Int64)}
	}
	if gqlPrimitiveValue.Float64 != nil {
		primitiveValue["value_float64"] = []interface{}{*gqlPrimitiveValue.Float64}
	}
	if gqlPrimitiveValue.String != nil {
		primitiveValue["value_string"] = []interface{}{*gqlPrimitiveValue.String}
	}
	if gqlPrimitiveValue.Timestamp != nil {
		primitiveValue["value_timestamp"] = []interface{}{gqlPrimitiveValue.Timestamp.String()}
	}
	if gqlPrimitiveValue.Duration != nil {
		dur := time.Duration(int64(*gqlPrimitiveValue.Duration))
		primitiveValue["value_duration"] = []interface{}{dur.String()}
	}
}

func monitorV2FlattenGroupings(gqlGroupings []gql.MonitorV2Column) []interface{} {
	var groupings []interface{}
	for _, gqlGrouping := range gqlGroupings {
		grouping := map[string]interface{}{}
		if gqlGrouping.LinkColumn != nil {
			grouping["link_column"] = monitorV2FlattenLinkColumn(*gqlGrouping.LinkColumn)
		}
		if gqlGrouping.ColumnPath != nil {
			grouping["column_path"] = monitorV2FlattenColumnPath(*gqlGrouping.ColumnPath)
		}
		if gqlGrouping.CorrelationTag != nil {
			grouping["correlation_tag"] = monitorV2FlattenCorrelationTag(*gqlGrouping.CorrelationTag)
		}
		groupings = append(groupings, grouping)
	}
	return groupings
}

func monitorV2FlattenServiceBindings(gqlBindings []gql.MonitorV2ServiceBinding) []interface{} {
	var bindings []interface{}
	for _, b := range gqlBindings {
		bindings = append(bindings, map[string]interface{}{
			"service_name":      monitorV2FlattenServiceBindingValue(b.ServiceName),
			"environment":       monitorV2FlattenServiceBindingValue(b.Environment),
			"service_namespace": monitorV2FlattenServiceBindingValue(b.ServiceNamespace),
		})
	}
	return bindings
}

func monitorV2FlattenServiceBindingValue(gqlValue gql.MonitorV2ServiceBindingValue) []interface{} {
	value := map[string]interface{}{}
	if gqlValue.Value != nil {
		value["value"] = *gqlValue.Value
	}
	// MatchMode is nullable on read; default to "exact" to match the schema Default.
	if gqlValue.MatchMode != nil {
		value["match_mode"] = toSnake(string(*gqlValue.MatchMode))
	} else {
		value["match_mode"] = toSnake(string(gql.MonitorV2ServiceBindingMatchModeExact))
	}
	return []interface{}{value}
}

func monitorV2FlattenColumnPath(gqlColumnPath gql.MonitorV2ColumnPath) []interface{} {
	columnPath := map[string]interface{}{
		"name": gqlColumnPath.Name,
	}
	if gqlColumnPath.Path != nil {
		columnPath["path"] = *gqlColumnPath.Path
	}
	return []interface{}{columnPath}
}

func monitorV2FlattenLinkColumn(gqlLinkColumn gql.MonitorV2LinkColumn) []interface{} {
	linkColumn := map[string]interface{}{
		"name": gqlLinkColumn.Name,
	}
	return []interface{}{linkColumn}
}

func monitorV2FlattenScheduling(gqlScheduling gql.MonitorV2Scheduling) []interface{} {
	scheduling := map[string]interface{}{}
	if gqlScheduling.Interval != nil {
		scheduling["interval"] = monitorV2FlattenIntervalSchedule(*gqlScheduling.Interval)
	}
	if gqlScheduling.Transform != nil {
		scheduling["transform"] = monitorV2FlattenTransformSchedule(*gqlScheduling.Transform)
	}
	if gqlScheduling.Scheduled != nil {
		scheduling["scheduled"] = monitorV2FlattenScheduledSchedule(*gqlScheduling.Scheduled)
	}
	return []interface{}{scheduling}
}

func monitorV2FlattenIntervalSchedule(gqlIntervalSchedule gql.MonitorV2IntervalSchedule) []interface{} {
	intervalSchedule := map[string]interface{}{
		"interval":  gqlIntervalSchedule.Interval.String(),
		"randomize": gqlIntervalSchedule.Randomize.String(),
	}
	return []interface{}{intervalSchedule}
}

func monitorV2FlattenTransformSchedule(gqlTransformSchedule gql.MonitorV2TransformSchedule) []interface{} {
	transformSchedule := map[string]interface{}{
		"freshness_goal": gqlTransformSchedule.FreshnessGoal.String(),
	}
	return []interface{}{transformSchedule}
}

func monitorV2FlattenScheduledSchedule(gqlCronSchedule gql.MonitorV2CronSchedule) []any {
	cronSchedule := map[string]any{
		"timezone": gqlCronSchedule.Timezone,
	}
	if gqlCronSchedule.RawCron != nil {
		cronSchedule["raw_cron"] = *gqlCronSchedule.RawCron
	}
	if gqlCronSchedule.AlarmMode != nil {
		cronSchedule["alarm_mode"] = toSnake(string(*gqlCronSchedule.AlarmMode))
	}
	return []any{cronSchedule}
}

func newMonitorV2ActionAndRelationInputs(data *schema.ResourceData) (actions []gql.MonitorV2ActionAndRelationInput, diags diag.Diagnostics) {
	inActions, ok := data.GetOk("actions")
	if !ok {
		return nil, diags
	}
	for i := range inActions.([]interface{}) {
		actionRelation, err := newMonitorV2ActionAndRelation(fmt.Sprintf("actions.%d.", i), data)
		if err != nil {
			return nil, err
		}
		actions = append(actions, *actionRelation)
	}

	return
}

func newMonitorV2Input(data *schema.ResourceData, defaultOpalVersion *string) (input *gql.MonitorV2Input, diags diag.Diagnostics) {
	// required
	definitionInput, diags := newMonitorV2DefinitionInput(data, defaultOpalVersion)
	if diags.HasError() {
		return nil, diags
	}
	ruleKind := toCamel(data.Get("rule_kind").(string))
	name := data.Get("name").(string)

	// instantiation
	input = &gql.MonitorV2Input{
		Definition: *definitionInput,
		RuleKind:   gql.MonitorV2RuleKind(ruleKind),
		Name:       name,
	}

	// optionals
	if v, ok := data.GetOk("icon_url"); ok {
		input.IconUrl = stringPtr(v.(string))
	}
	if v, ok := data.GetOk("description"); ok {
		input.Description = stringPtr(v.(string))
	}
	input.Disabled = boolPtr(data.Get("disabled").(bool))
	if v, ok := data.GetOk("ai_triaging_mode"); ok {
		mode := gql.MonitorV2AiTriagingMode(toCamel(v.(string)))
		input.AiTriagingMode = &mode
	}
	if v, ok := data.GetOk("ai_sre_trigger_levels"); ok {
		input.AiSreTriggerLevels = []gql.MonitorV2AlarmLevel{}
		for _, level := range v.(*schema.Set).List() {
			if level.(string) != monitorV2AiSreNoTriggerLevel {
				input.AiSreTriggerLevels = append(input.AiSreTriggerLevels, gql.MonitorV2AlarmLevel(toCamel(level.(string))))
			}
		}
	}
	if v, ok := data.GetOk("ai_sre_max_investigations_per_monitor"); ok {
		input.AiSreMaxInvestigationsPerMonitor = types.Int64Scalar(v.(int)).Ptr()
	}
	if v, ok := data.GetOk("ai_sre_investigation_window"); ok {
		window, _ := time.ParseDuration(v.(string))
		input.AiSreInvestigationWindowSeconds = types.Int64Scalar(window / time.Second).Ptr()
	}

	// Always set ObjectTags, even if empty, to allow clearing tags
	input.ObjectTags = objectTagsInputFromReader(data)

	return input, diags
}

func newMonitorV2DefinitionInput(data *schema.ResourceData, defaultOpalVersion *string) (defnInput *gql.MonitorV2DefinitionInput, diags diag.Diagnostics) {
	// required
	query, diags := newQuery(data, defaultOpalVersion)
	if diags.HasError() {
		return nil, diags
	}
	if query == nil {
		return nil, diag.Errorf("no query provided")
	}
	rules := make([]gql.MonitorV2RuleInput, 0)
	for i := range data.Get("rules").([]interface{}) {
		rule, diags := newMonitorV2RuleInput(fmt.Sprintf("rules.%d.", i), data)
		if diags.HasError() {
			return nil, diags
		}
		rules = append(rules, *rule)
	}
	scheduling, schedulingDiags := newMonitorV2SchedulingInput("scheduling.0.", data)
	diags = append(diags, schedulingDiags...)
	if diags.HasError() {
		return nil, diags
	}

	// instantiation
	defnInput = &gql.MonitorV2DefinitionInput{
		InputQuery: *query,
		Rules:      rules,
		Scheduling: scheduling,
	}

	// optionals
	if _, ok := data.GetOk("rule_template"); ok {
		ruleTemplate, diags := newMonitorV2RuleTemplateInput("rule_template.0.", data)
		if diags.HasError() {
			return nil, diags
		}
		defnInput.RuleTemplate = ruleTemplate
	}

	if _, ok := data.GetOk("no_data_rules"); ok {
		noDataRules := make([]gql.MonitorV2NoDataRuleInput, 0)
		for i := range data.Get("no_data_rules").([]interface{}) {
			noDataRule, diags := newMonitorV2NoDataRuleInput(fmt.Sprintf("no_data_rules.%d.", i), data)
			if diags.HasError() {
				return nil, diags
			}
			noDataRules = append(noDataRules, *noDataRule)
		}
		defnInput.NoDataRules = noDataRules
	}

	if v, ok := data.GetOk("data_stabilization_delay"); ok {
		dataStabilizationDelay, _ := types.ParseDurationScalar(v.(string))
		defnInput.DataStabilizationDelay = dataStabilizationDelay
	}
	// -1 is a sentinel value to indicate null, see comments above for max_alerts_per_hour
	// (don't want to use GetOk since 0 is a valid value here, and GetOk would return !ok for 0)
	v := data.Get("max_alerts_per_hour").(int)
	if v == -1 {
		defnInput.MaxAlertsPerHour = nil // translate -1 to null (defaults to nil anyway but added for clarity)
	} else {
		defnInput.MaxAlertsPerHour = types.Int64Scalar(v).Ptr()
	}

	if _, ok := data.GetOk("groupings"); ok {
		groupings := make([]gql.MonitorV2ColumnInput, 0)
		for i := range data.Get("groupings").([]interface{}) {
			colInput, diags := newMonitorV2ColumnInput(fmt.Sprintf("groupings.%d.", i), data)
			if diags.HasError() {
				return nil, diags
			}
			groupings = append(groupings, *colInput)
		}
		defnInput.Groupings = groupings
	}

	if _, ok := data.GetOk("service_bindings"); ok {
		serviceBindings := make([]gql.MonitorV2ServiceBindingInput, 0)
		for i := range data.Get("service_bindings").([]interface{}) {
			binding, diags := newMonitorV2ServiceBindingInput(fmt.Sprintf("service_bindings.%d.", i), data)
			if diags.HasError() {
				return nil, diags
			}
			serviceBindings = append(serviceBindings, *binding)
		}
		defnInput.ServiceBindings = serviceBindings
	}
	if lookbackTimeStr, ok := data.GetOk("lookback_time"); ok {
		lookbackTime, err := types.ParseDurationScalar(lookbackTimeStr.(string))
		if err != nil {
			return nil, diag.Errorf("lookback_time is invalid: %s", err.Error())
		}
		defnInput.LookbackTime = lookbackTime
	} else {
		lookbackTime, err := types.ParseDurationScalar("0")
		if err != nil {
			return nil, diag.Errorf("lookback_time is invalid: %s", err.Error())
		}
		defnInput.LookbackTime = lookbackTime
	}

	if v, ok := data.GetOk("custom_variables"); ok {
		defnInput.CustomVariables = types.JsonObject(v.(string)).Ptr()
	}

	return defnInput, diags
}

func newMonitorV2NoDataRuleInput(path string, data *schema.ResourceData) (noDataRule *gql.MonitorV2NoDataRuleInput, diags diag.Diagnostics) {
	// instantiation
	noDataRule = &gql.MonitorV2NoDataRuleInput{}

	// optionals
	if v, ok := data.GetOk(fmt.Sprintf("%sexpiration", path)); ok {
		expiration, _ := types.ParseDurationScalar(v.(string))
		noDataRule.Expiration = expiration
	}
	if _, ok := data.GetOk(fmt.Sprintf("%sthreshold", path)); ok {
		threshold, diags := newMonitorV2ThresholdRuleInput(fmt.Sprintf("%sthreshold.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		noDataRule.Threshold = threshold
	}
	if _, ok := data.GetOk(fmt.Sprintf("%sanomaly", path)); ok {
		anomaly, diags := newMonitorV2AnomalyRuleInput(fmt.Sprintf("%sanomaly.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		noDataRule.Anomaly = anomaly
	}

	return noDataRule, diags
}

func newMonitorV2SchedulingInput(path string, data *schema.ResourceData) (scheduling *gql.MonitorV2SchedulingInput, diags diag.Diagnostics) {
	// instantiation
	scheduling = &gql.MonitorV2SchedulingInput{}

	// optionals
	if _, ok := data.GetOk(fmt.Sprintf("%sinterval", path)); ok {
		interval, diags := newMonitorV2IntervalScheduleInput(fmt.Sprintf("%sinterval.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		scheduling.Interval = interval
	}
	if _, ok := data.GetOk(fmt.Sprintf("%stransform", path)); ok {
		transform, diags := newMonitorV2TransformScheduleInput(fmt.Sprintf("%stransform.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		scheduling.Transform = transform
	}
	if _, ok := data.GetOk(fmt.Sprintf("%sscheduled", path)); ok {
		sched, diags := newMonitorV2ScheduledScheduleInput(fmt.Sprintf("%sscheduled.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		scheduling.Scheduled = sched
	}
	if scheduling.Interval == nil && scheduling.Transform == nil && scheduling.Scheduled == nil {
		return nil, diags
	}

	return scheduling, diags
}

func newMonitorV2IntervalScheduleInput(path string, data *schema.ResourceData) (interval *gql.MonitorV2IntervalScheduleInput, diags diag.Diagnostics) {
	// required
	intervalField := data.Get(fmt.Sprintf("%sinterval", path)).(string)
	randomizeField := data.Get(fmt.Sprintf("%srandomize", path)).(string)
	intervalDuration, _ := types.ParseDurationScalar(intervalField)
	randomizeDuration, _ := types.ParseDurationScalar(randomizeField)

	// instantiation
	interval = &gql.MonitorV2IntervalScheduleInput{
		Interval:  *intervalDuration,
		Randomize: *randomizeDuration,
	}

	return interval, diags
}

func newMonitorV2TransformScheduleInput(path string, data *schema.ResourceData) (transform *gql.MonitorV2TransformScheduleInput, diags diag.Diagnostics) {
	// required
	transformField := data.Get(fmt.Sprintf("%sfreshness_goal", path)).(string)
	transformDuration, _ := types.ParseDurationScalar(transformField)

	// instantiation
	transform = &gql.MonitorV2TransformScheduleInput{FreshnessGoal: *transformDuration}

	return transform, diags
}

func newMonitorV2ScheduledScheduleInput(path string, data *schema.ResourceData) (cron *gql.MonitorV2CronScheduleInput, diags diag.Diagnostics) {
	// required
	timezoneField := data.Get(fmt.Sprintf("%stimezone", path)).(string)

	cron = &gql.MonitorV2CronScheduleInput{
		Timezone: timezoneField,
	}

	// optionals
	if rawCron, ok := data.GetOk(fmt.Sprintf("%sraw_cron", path)); ok {
		rawCronStr, _ := rawCron.(string)
		cron.RawCron = &rawCronStr
	}

	// alarm_mode is optional and gated by a customer feature flag on the
	// backend, which rejects any non-nil alarmMode when the flag is off. Only
	// send a value when the user explicitly set one (mirrors raw_cron above).
	if v, ok := data.GetOk(fmt.Sprintf("%salarm_mode", path)); ok {
		alarmMode := gql.MonitorV2AlarmMode(toCamel(v.(string)))
		cron.AlarmMode = &alarmMode
	}

	return cron, nil
}

func newMonitorV2RuleInput(path string, data *schema.ResourceData) (rule *gql.MonitorV2RuleInput, diags diag.Diagnostics) {
	// required
	level := toCamel(data.Get(fmt.Sprintf("%slevel", path)).(string))

	// instantiation
	rule = &gql.MonitorV2RuleInput{Level: gql.MonitorV2AlarmLevel(level)}

	// optionals
	nRules := 0
	if _, ok := data.GetOk(fmt.Sprintf("%scount", path)); ok {
		count, diags := newMonitorV2CountRuleInput(fmt.Sprintf("%scount.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		rule.Count = count
		nRules++
	}
	if _, ok := data.GetOk(fmt.Sprintf("%sthreshold", path)); ok {
		threshold, diags := newMonitorV2ThresholdRuleInput(fmt.Sprintf("%sthreshold.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		rule.Threshold = threshold
		nRules++
	}
	if _, ok := data.GetOk(fmt.Sprintf("%spromote", path)); ok {
		promote, diags := newMonitorV2PromoteRuleInput(fmt.Sprintf("%spromote.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		rule.Promote = promote
		nRules++
	}
	if _, ok := data.GetOk(fmt.Sprintf("%sanomaly", path)); ok {
		anomaly, diags := newMonitorV2AnomalyRuleInput(fmt.Sprintf("%sanomaly.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		rule.Anomaly = anomaly
		nRules++
	}
	if nRules != 1 {
		return nil, diag.Errorf("exactly one of count, threshold, promote, or anomaly must be specified")
	}

	return rule, diags
}

func newMonitorV2CountRuleInput(path string, data *schema.ResourceData) (count *gql.MonitorV2CountRuleInput, diags diag.Diagnostics) {
	// required
	comparisonInputs := make([]gql.MonitorV2ComparisonInput, 0)
	for i := range data.Get(fmt.Sprintf("%scompare_values", path)).([]interface{}) {
		comparisonInput, diags := newMonitorV2ComparisonInput(fmt.Sprintf("%scompare_values.%d.", path, i), data)
		if diags.HasError() {
			return nil, diags
		}
		comparisonInputs = append(comparisonInputs, *comparisonInput)
	}

	// instantiation
	count = &gql.MonitorV2CountRuleInput{
		CompareValues: comparisonInputs,
	}

	// optionals
	if _, ok := data.GetOk(fmt.Sprintf("%scompare_groups", path)); ok {
		compareGroups := make([]gql.MonitorV2ColumnComparisonInput, 0)
		for i := range data.Get(fmt.Sprintf("%scompare_groups", path)).([]interface{}) {
			columnComparison, diags := newMonitorV2ColumnComparisonInput(fmt.Sprintf("%scompare_groups.%d.", path, i), data)
			if diags.HasError() {
				return nil, diags
			}
			compareGroups = append(compareGroups, *columnComparison)
		}
		count.CompareGroups = compareGroups
	}

	return count, diags
}

func newMonitorV2ComparisonInput(path string, data *schema.ResourceData) (comparison *gql.MonitorV2ComparisonInput, diags diag.Diagnostics) {
	// required
	compareFn := gql.MonitorV2ComparisonFunction(toCamel(data.Get(fmt.Sprintf("%scompare_fn", path)).(string)))
	var compareValue gql.PrimitiveValueInput
	diags = newMonitorV2PrimitiveValue(path, data, &compareValue)
	if diags.HasError() {
		return nil, diags
	}

	// instantiation
	comparison = &gql.MonitorV2ComparisonInput{
		CompareFn:    compareFn,
		CompareValue: compareValue,
	}

	return comparison, diags
}

func newMonitorV2ThresholdRuleInput(path string, data *schema.ResourceData) (threshold *gql.MonitorV2ThresholdRuleInput, diags diag.Diagnostics) {
	// required
	valueColumnName := data.Get(fmt.Sprintf("%svalue_column_name", path)).(string)
	aggregation := gql.MonitorV2ValueAggregation(toCamel(data.Get(fmt.Sprintf("%saggregation", path)).(string)))

	// instantiation
	threshold = &gql.MonitorV2ThresholdRuleInput{
		ValueColumnName: valueColumnName,
		Aggregation:     aggregation,
	}

	// optionals
	if _, ok := data.GetOk(fmt.Sprintf("%scompare_values", path)); ok {
		compareValues := []gql.MonitorV2ComparisonInput{}
		for i := range data.Get(fmt.Sprintf("%scompare_values", path)).([]interface{}) {
			comparisonInput, diags := newMonitorV2ComparisonInput(fmt.Sprintf("%scompare_values.%d.", path, i), data)
			if diags.HasError() {
				return threshold, diags
			}
			compareValues = append(compareValues, *comparisonInput)
		}
		threshold.CompareValues = compareValues
	}
	if _, ok := data.GetOk(fmt.Sprintf("%scompare_groups", path)); ok {
		compareGroups := make([]gql.MonitorV2ColumnComparisonInput, 0)
		for i := range data.Get(fmt.Sprintf("%scompare_groups", path)).([]interface{}) {
			columnComparison, diags := newMonitorV2ColumnComparisonInput(fmt.Sprintf("%scompare_groups.%d.", path, i), data)
			if diags.HasError() {
				return nil, diags
			}
			compareGroups = append(compareGroups, *columnComparison)
		}
		threshold.CompareGroups = compareGroups
	}

	return threshold, diags
}

func newMonitorV2PromoteRuleInput(prefix string, data *schema.ResourceData) (promoteRule *gql.MonitorV2PromoteRuleInput, diags diag.Diagnostics) {
	// instantiation
	promoteRule = &gql.MonitorV2PromoteRuleInput{}

	// optionals
	if _, ok := data.GetOk(fmt.Sprintf("%scompare_columns", prefix)); ok {
		compareColumns := make([]gql.MonitorV2ColumnComparisonInput, 0)
		for i := range data.Get(fmt.Sprintf("%scompare_columns", prefix)).([]interface{}) {
			input, diags := newMonitorV2ColumnComparisonInput(fmt.Sprintf("%scompare_columns.%d.", prefix, i), data)
			if diags.HasError() {
				return nil, diags
			}
			compareColumns = append(compareColumns, *input)
		}
		promoteRule.CompareColumns = compareColumns
	}

	return promoteRule, diags
}

func newMonitorV2AnomalyRuleInput(path string, data *schema.ResourceData) (anomalyRule *gql.MonitorV2AnomalyRuleInput, diags diag.Diagnostics) {
	anomalyRule = &gql.MonitorV2AnomalyRuleInput{}

	if v, ok := data.GetOk(fmt.Sprintf("%scompare_percentage", path)); ok {
		cp := types.Int64Scalar(v.(int))
		anomalyRule.ComparePercentage = &cp
	}
	if _, ok := data.GetOk(fmt.Sprintf("%scompare_groups", path)); ok {
		compareGroups := make([]gql.MonitorV2ColumnComparisonInput, 0)
		for i := range data.Get(fmt.Sprintf("%scompare_groups", path)).([]interface{}) {
			columnComparison, diags := newMonitorV2ColumnComparisonInput(fmt.Sprintf("%scompare_groups.%d.", path, i), data)
			if diags.HasError() {
				return nil, diags
			}
			compareGroups = append(compareGroups, *columnComparison)
		}
		anomalyRule.CompareGroups = compareGroups
	}

	return anomalyRule, diags
}

func newMonitorV2RuleTemplateInput(path string, data *schema.ResourceData) (ruleTemplate *gql.MonitorV2RuleTemplateInput, diags diag.Diagnostics) {
	ruleTemplate = &gql.MonitorV2RuleTemplateInput{}

	if _, ok := data.GetOk(fmt.Sprintf("%sanomaly", path)); ok {
		anomaly, diags := newMonitorV2AnomalyRuleTemplateInput(fmt.Sprintf("%sanomaly.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		ruleTemplate.Anomaly = anomaly
	}

	return ruleTemplate, diags
}

func newMonitorV2AnomalyRuleTemplateInput(path string, data *schema.ResourceData) (template *gql.MonitorV2AnomalyRuleTemplateInput, diags diag.Diagnostics) {
	valueColumnName := data.Get(fmt.Sprintf("%svalue_column_name", path)).(string)
	compareFn := gql.MonitorV2BoundComparisonFunction(toCamel(data.Get(fmt.Sprintf("%scompare_fn", path)).(string)))

	template = &gql.MonitorV2AnomalyRuleTemplateInput{
		ValueColumnName: valueColumnName,
		CompareFn:       compareFn,
	}

	// computationWindow is optional on the backend: when omitted, the backend picks a
	// value dynamically based on lookback_time. Only send it when the user set it.
	if v, ok := data.GetOk(fmt.Sprintf("%scomputation_window", path)); ok {
		computationWindow, err := types.ParseDurationScalar(v.(string))
		if err != nil {
			return nil, diag.Errorf("computation_window is invalid: %s", err.Error())
		}
		template.ComputationWindow = computationWindow
	}

	if _, ok := data.GetOk(fmt.Sprintf("%sseasonal_algorithm", path)); ok {
		seasonal := &gql.MonitorV2SeasonalAlgorithmInput{}
		if raw, ok := data.GetOk(fmt.Sprintf("%sseasonal_algorithm.0.sensitivity", path)); ok {
			sensitivity := gql.MonitorV2AnomalySeasonalSensitivity(toCamel(raw.(string)))
			seasonal.Sensitivity = &sensitivity
		}
		template.SeasonalAlgorithm = seasonal
	} else {
		// Basic algorithm: always write basicAlgorithmTyped to the API.
		//
		// numStandardDeviations is required by the deployed backend on
		// basicAlgorithmTyped when using the basic algorithm family; seasonal
		// monitors don't use it.
		//
		// Read from basic_algorithm.num_standard_deviations (canonical) first, then
		// fall back to the deprecated top-level field for old-style configs that
		// pair basic_algorithm {} with num_standard_deviations at the anomaly level.
		numStdDevs := types.Int64Scalar(2)
		if n := data.Get(fmt.Sprintf("%sbasic_algorithm.0.num_standard_deviations", path)).(int); n != 0 {
			numStdDevs = types.Int64Scalar(n)
		} else if n := data.Get(fmt.Sprintf("%snum_standard_deviations", path)).(int); n != 0 {
			numStdDevs = types.Int64Scalar(n)
		}

		template.BasicAlgorithmTyped = &gql.MonitorV2BasicAlgorithmInput{
			NumStandardDeviations: numStdDevs,
		}
	}

	return template, diags
}

func newMonitorV2ColumnComparisonInput(path string, data *schema.ResourceData) (comparison *gql.MonitorV2ColumnComparisonInput, diags diag.Diagnostics) {
	// required
	compareValues := make([]gql.MonitorV2ComparisonInput, 0)
	for i := range data.Get(fmt.Sprintf("%scompare_values", path)).([]interface{}) {
		comparisonInput, diags := newMonitorV2ComparisonInput(fmt.Sprintf("%scompare_values.%d.", path, i), data)
		if diags.HasError() {
			return nil, diags
		}
		compareValues = append(compareValues, *comparisonInput)
	}
	columnInput, diags := newMonitorV2ColumnInput(fmt.Sprintf("%scolumn.0.", path), data)
	if diags.HasError() {
		return nil, diags
	}

	// instantiation
	comparison = &gql.MonitorV2ColumnComparisonInput{
		Column:        *columnInput,
		CompareValues: compareValues,
	}

	return comparison, diags
}

func newMonitorV2ColumnInput(path string, data *schema.ResourceData) (column *gql.MonitorV2ColumnInput, diags diag.Diagnostics) {
	// instantiation
	column = &gql.MonitorV2ColumnInput{}

	// optional
	if _, ok := data.GetOk(fmt.Sprintf("%slink_column", path)); ok {
		linkColumn, diags := newMonitorV2LinkColumnInput(fmt.Sprintf("%slink_column.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		column.LinkColumn = linkColumn
	}

	if _, ok := data.GetOk(fmt.Sprintf("%scolumn_path", path)); ok {
		columnPath, diags := newMonitorV2ColumnPathInput(fmt.Sprintf("%scolumn_path.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		column.ColumnPath = columnPath
	}

	if _, ok := data.GetOk(fmt.Sprintf("%scorrelation_tag", path)); ok {
		correlationTag, diags := newMonitorV2CorrelationTagInput(fmt.Sprintf("%scorrelation_tag.0.", path), data)
		if diags.HasError() {
			return nil, diags
		}
		column.CorrelationTag = correlationTag
	}

	return column, diags
}

func newMonitorV2CorrelationTagInput(path string, data *schema.ResourceData) (tag *gql.MonitorV2CorrelationTagInput, diags diag.Diagnostics) {
	// required
	name := data.Get(fmt.Sprintf("%stag", path)).(string)

	// instantiation
	tag = &gql.MonitorV2CorrelationTagInput{Tag: name}

	return tag, diags
}

func newMonitorV2ServiceBindingInput(path string, data *schema.ResourceData) (binding *gql.MonitorV2ServiceBindingInput, diags diag.Diagnostics) {
	// all three dimensions are required
	serviceName, diags := newMonitorV2ServiceBindingValueInput(fmt.Sprintf("%sservice_name.0.", path), data)
	if diags.HasError() {
		return nil, diags
	}
	environment, diags := newMonitorV2ServiceBindingValueInput(fmt.Sprintf("%senvironment.0.", path), data)
	if diags.HasError() {
		return nil, diags
	}
	serviceNamespace, diags := newMonitorV2ServiceBindingValueInput(fmt.Sprintf("%sservice_namespace.0.", path), data)
	if diags.HasError() {
		return nil, diags
	}

	binding = &gql.MonitorV2ServiceBindingInput{
		ServiceName:      *serviceName,
		Environment:      *environment,
		ServiceNamespace: *serviceNamespace,
	}

	return binding, diags
}

func newMonitorV2ServiceBindingValueInput(path string, data *schema.ResourceData) (value *gql.MonitorV2ServiceBindingValueInput, diags diag.Diagnostics) {
	value = &gql.MonitorV2ServiceBindingValueInput{}

	// match_mode has a "exact" default, so data.Get always returns a non-empty string.
	matchMode := gql.MonitorV2ServiceBindingMatchMode(toCamel(data.Get(fmt.Sprintf("%smatch_mode", path)).(string)))
	value.MatchMode = &matchMode

	// value is optional; an empty string is treated as absent.
	if v, ok := data.GetOk(fmt.Sprintf("%svalue", path)); ok {
		s := v.(string)
		value.Value = &s
	}

	// Mirror the backend's value/match_mode pairing rule so users get a fast, local error.
	switch matchMode {
	case gql.MonitorV2ServiceBindingMatchModeExact:
		if value.Value == nil {
			return nil, diag.Errorf("service binding dimension with match_mode=exact requires a non-empty value (path %q)", path)
		}
	case gql.MonitorV2ServiceBindingMatchModeWildcard:
		if value.Value != nil {
			return nil, diag.Errorf("service binding dimension with match_mode=wildcard must not set value (path %q)", path)
		}
	}

	return value, diags
}

func newMonitorV2LinkColumnInput(path string, data *schema.ResourceData) (column *gql.MonitorV2LinkColumnInput, diags diag.Diagnostics) {
	// required
	name := data.Get(fmt.Sprintf("%sname", path)).(string)

	// instantiation
	column = &gql.MonitorV2LinkColumnInput{Name: name}

	return column, diags
}

func newMonitorV2ColumnPathInput(path string, data *schema.ResourceData) (column *gql.MonitorV2ColumnPathInput, diags diag.Diagnostics) {
	// required
	name := data.Get(fmt.Sprintf("%sname", path)).(string)

	// instantiation
	column = &gql.MonitorV2ColumnPathInput{Name: name}

	// optionals
	if v, ok := data.GetOk(fmt.Sprintf("%spath", path)); ok {
		p := v.(string)
		column.Path = &p
	}

	return column, diags
}

func newMonitorV2PrimitiveValue(path string, data *schema.ResourceData, ret *gql.PrimitiveValueInput) diag.Diagnostics {
	valueBool, hasBool := data.GetOk(fmt.Sprintf("%svalue_bool", path))
	valueInt, hasInt := data.GetOk(fmt.Sprintf("%svalue_int64", path))
	valueFloat, hasFloat := data.GetOk(fmt.Sprintf("%svalue_float64", path))
	valueString, hasString := data.GetOk(fmt.Sprintf("%svalue_string", path))
	valueDuration, hasDuration := data.GetOk(fmt.Sprintf("%svalue_duration", path))
	valueTimestamp, hasTimestamp := data.GetOk(fmt.Sprintf("%svalue_timestamp", path))

	nvalue := 0
	var kinds []string
	if hasBool && valueBool != nil && len(valueBool.([]interface{})) > 0 {
		b := valueBool.([]interface{})[0].(bool)
		ret.Bool = &b
		nvalue++
		kinds = append(kinds, "value_bool")
	}
	if hasInt && valueInt != nil && len(valueInt.([]interface{})) > 0 {
		i64 := types.Int64Scalar(valueInt.([]interface{})[0].(int))
		ret.Int64 = &i64
		nvalue++
		kinds = append(kinds, "value_int64")
	}
	if hasFloat && valueFloat != nil && len(valueFloat.([]interface{})) > 0 {
		vlt := valueFloat.([]interface{})[0].(float64)
		ret.Float64 = &vlt
		nvalue++
		kinds = append(kinds, "value_float64")
	}
	if hasString && valueString != nil && len(valueString.([]interface{})) > 0 {
		// For some reason terraform parses [""] as [null] so we explicitly check for nil
		// and treat it as an empty string. This only happens for strings.
		v := valueString.([]interface{})[0]
		var vstr string
		if v != nil {
			vstr = v.(string)
		}
		ret.String = &vstr
		nvalue++
		kinds = append(kinds, "value_string")
	}
	if hasDuration && valueDuration != nil && len(valueDuration.([]interface{})) > 0 {
		dur, _ := time.ParseDuration(valueDuration.([]interface{})[0].(string))
		i64 := types.Int64Scalar(dur.Nanoseconds())
		ret.Duration = &i64
		nvalue++
		kinds = append(kinds, "value_duration")
	}
	if hasTimestamp && valueTimestamp != nil && len(valueTimestamp.([]interface{})) > 0 {
		tsp, _ := time.Parse(time.RFC3339, valueTimestamp.([]interface{})[0].(string))
		tss := types.TimeScalar(tsp)
		ret.Timestamp = &tss
		nvalue++
		kinds = append(kinds, "value_timestamp")
	}
	if nvalue == 0 {
		return diag.Errorf("A value must be specified (value_string, value_bool, etc). Path = %s", path)
	}
	if nvalue > 1 {
		return diag.Errorf("Only one value may be specified (value_string, value_bool, etc); there are %d: %s. Path = %s", len(kinds), strings.Join(kinds, ","), path)
	}
	return nil
}

func newMonitorV2ActionAndRelation(path string, data *schema.ResourceData) (*gql.MonitorV2ActionAndRelationInput, diag.Diagnostics) {
	var result gql.MonitorV2ActionAndRelationInput
	actionPath := fmt.Sprintf("%saction.0.", path)
	conditionsPath := fmt.Sprintf("%sconditions.0", path)

	// One of "action" or "oid" must be provided. If "action" is provided, then it's an inline action
	// of this monitor. If "oid" is provided, then it's a reference to a shared action.

	// Checking .type instead of just action.0 because the Terraform SDK isn't great at checking for
	// existence of "object" types. More specifically, when an inline action is removed or replaced
	// by a shared action, it still thinks action.0 exists. The reason for this is because it falls
	// back to the "state" if the "diff" doesn't contain a value, and the state still contains the old
	// value. It does end up replacing the result.Value with the new value (empty) for each map entry,
	// but leaves result.Exists as true.
	// (see https://github.com/hashicorp/terraform-plugin-sdk/blob/77f585e21b398feb244cbb1890cb3d1a29ffb083/helper/schema/field_reader_diff.go#L162)
	_, actionExists := data.GetOk(fmt.Sprintf("%stype", actionPath))
	_, oidExists := data.GetOk(fmt.Sprintf("%soid", path))
	if actionExists == oidExists {
		return nil, diag.Errorf("Exactly one of 'action' or 'oid' must be provided. Path = %s", path)
	}

	if actionExists {
		actInput, err := newMonitorV2ActionInput(actionPath, data)
		if err != nil {
			return nil, err
		}

		// override default instantiation and force these to be private (inline) actions.
		var inline = true
		actInput.Inline = &inline
		result.Action = actInput
	} else {
		actOID, _ := oid.NewOID(data.Get(fmt.Sprintf("%soid", path)).(string))
		result.ActionID = &actOID.Id
	}

	// optional
	if _, ok := data.GetOk(fmt.Sprintf("%slevels", path)); ok {
		result.Levels = make([]gql.MonitorV2AlarmLevel, 0)
		for i := range data.Get(fmt.Sprintf("%slevels", path)).([]interface{}) {
			result.Levels = append(result.Levels, gql.MonitorV2AlarmLevel(toCamel(data.Get(fmt.Sprintf("%slevels.%d", path, i)).(string))))
		}
	}

	if v, ok := data.GetOk(fmt.Sprintf("%ssend_end_notifications", path)); ok {
		boolVal := v.(bool)
		result.SendEndNotifications = &boolVal
	}

	if v, ok := data.GetOk(fmt.Sprintf("%ssend_reminders_interval", path)); ok {
		stringVal := v.(string)
		interval, _ := types.ParseDurationScalar(stringVal)
		result.SendRemindersInterval = interval
	}

	if _, ok := data.GetOk(conditionsPath); ok {
		if exprInput, err := newMonitorV2ComparisonExpressionInput(fmt.Sprintf("%s.", conditionsPath), data); err != nil {
			return nil, err
		} else {
			result.Conditions = exprInput
		}
	}

	return &result, nil
}

func newMonitorV2ComparisonExpressionInput(path string, data *schema.ResourceData) (input *gql.MonitorV2ComparisonExpressionInput, diags diag.Diagnostics) {
	operator := toCamel(data.Get(fmt.Sprintf("%soperator", path)).(string))
	input = &gql.MonitorV2ComparisonExpressionInput{
		Operator: gql.MonitorV2BooleanOperator(operator),
	}

	for i := range data.Get(fmt.Sprintf("%scompare_terms", path)).([]interface{}) {
		condPath := fmt.Sprintf("%scompare_terms.%d.", path, i)

		term := gql.MonitorV2ComparisonTermInput{}
		if c, d := newMonitorV2ComparisonInput(fmt.Sprintf("%scomparison.0.", condPath), data); d.HasError() {
			return nil, d
		} else {
			term.Comparison = *c
		}
		if c, d := newMonitorV2ColumnInput(fmt.Sprintf("%scolumn.0.", condPath), data); d.HasError() {
			return nil, d
		} else {
			term.Column = *c
		}

		input.CompareTerms = append(input.CompareTerms, term)
	}

	return
}
