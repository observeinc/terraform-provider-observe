package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	gql "github.com/observeinc/terraform-provider-observe/client/meta"
	"github.com/observeinc/terraform-provider-observe/client/meta/types"
	oid "github.com/observeinc/terraform-provider-observe/client/oid"
)

// setAll sets each field of data to its value.
func setAll(data *schema.ResourceData, values map[string]interface{}) error {
	for field, value := range values {
		if err := data.Set(field, value); err != nil {
			return err
		}
	}
	return nil
}

// decodeJsonFields decodes the non-empty JSON string fields of data.
func decodeJsonFields(data *schema.ResourceData, fields ...string) (map[string]interface{}, error) {
	decoded := make(map[string]interface{}, len(fields))
	for _, field := range fields {
		raw := data.Get(field).(string)
		if raw == "" {
			continue
		}
		var v interface{}
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, fmt.Errorf("failed to parse field '%s': %w", field, err)
		}
		decoded[field] = v
	}
	return decoded, nil
}

// encodeJsonFields replaces each value with its JSON encoding.
func encodeJsonFields(values map[string]interface{}) error {
	for field, v := range values {
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("failed to serialize field '%s': %w", field, err)
		}
		values[field] = string(b)
	}
	return nil
}

var (
	errObjectIDInvalid         = errors.New("object id is invalid")
	errNameMissing             = errors.New("name not set")
	errInputsMissing           = errors.New("no inputs defined")
	errStagesMissing           = errors.New("no stages defined")
	errInputNameMissing        = errors.New("name not set")
	errInputEmpty              = errors.New("dataset not set")
	errNameConflict            = errors.New("name already declared")
	errStageInputUnresolved    = errors.New("input could not be resolved")
	errStageInputMissing       = errors.New("input missing")
	errMoreThanOneOutputStages = errors.New("too many output stages")

	stringType = reflect.TypeOf("")

	idRegex = regexp.MustCompile(`^\d+$`)
)

// apply ValidateDiagFunc to every value in map
func validateMapValues(fn schema.SchemaValidateDiagFunc) schema.SchemaValidateDiagFunc {
	return func(i interface{}, path cty.Path) (diags diag.Diagnostics) {
		for k, v := range i.(map[string]interface{}) {
			diags = append(diags, fn(v, path.IndexString(k))...)
		}
		return diags
	}
}

// Verify we were provided a valid URL path, without query parameters or bogus input
func validatePath(i interface{}, path cty.Path) (diags diag.Diagnostics) {
	v := i.(string)
	u, err := url.Parse(v)
	if err != nil {
		return diag.Errorf("failed to parse as URL: %s", err)
	}

	if u.Path != v {
		// query parameters would be overwritten by tags
		return diag.Errorf("path must not contain query parameters or other directives")
	}

	return nil
}

func validateFilePath(extension *string) schema.SchemaValidateDiagFunc {
	return func(i interface{}, _ cty.Path) diag.Diagnostics {
		v := i.(string)
		_, err := filepath.Abs(v)
		if err != nil {
			return diag.Errorf("failed to parse as file path: %s", err)
		}
		if _, err := os.Stat(v); os.IsNotExist(err) {
			return diag.Errorf("file does not exist")
		}
		if extension != nil {
			if !strings.EqualFold(filepath.Ext(v), *extension) {
				return diag.Errorf("file must have extension %q", *extension)
			}
		}
		return nil
	}
}

func validateIsString() schema.SchemaValidateDiagFunc {
	return func(i interface{}, path cty.Path) (diags diag.Diagnostics) {
		if v, ok := i.(string); !ok {
			return append(diags, diag.Diagnostic{
				Severity:      diag.Error,
				Summary:       fmt.Sprintf("invalid map value: %v", v),
				AttributePath: path,
			})
		}
		return diags
	}
}

// Verify OID matches type
func validateOID(types ...oid.Type) schema.SchemaValidateDiagFunc {
	return func(i interface{}, path cty.Path) (diags diag.Diagnostics) {
		id, err := oid.NewOID(i.(string))
		if err != nil {
			return append(diags, diag.Diagnostic{
				Severity:      diag.Error,
				Summary:       err.Error(),
				AttributePath: path,
			})
		}
		for _, t := range types {
			if id.Type == t {
				return diags
			}
		}
		if len(types) > 0 {
			var s []string
			for _, t := range types {
				s = append(s, string(t))
			}
			return append(diags, diag.Diagnostic{
				Severity:      diag.Error,
				Summary:       "wrong type",
				Detail:        fmt.Sprintf("oid type must be %s", strings.Join(s, ", ")),
				AttributePath: path,
			})
		}
		return
	}
}

func validateOIDType(i interface{}, path cty.Path) (diags diag.Diagnostics) {
	t := oid.Type(i.(string))
	if !t.IsValid() {
		diags = append(diags, diag.Diagnostic{
			Severity:      diag.Error,
			Summary:       "invalid OID type",
			Detail:        fmt.Sprintf("invalid oid type: %s", t),
			AttributePath: path,
		})
	}

	return diags
}

const (
	CustomerIdMul          int64  = 137
	MinCustomerId          int64  = 100000000000
	MaxCustomerId          int64  = 200000000000
	MinUserId              int64  = 1000
	MaxUserId              int64  = 9999999
	InvalidObjectNameChars string = `:"\`
	MaxNameLength          int    = 127
)

func validateCID() schema.SchemaValidateDiagFunc {
	return func(i interface{}, path cty.Path) diag.Diagnostics {
		v, ok := i.(string)
		if !ok {
			return diag.Errorf("expected type of customer id to be string, got %v", i)
		}
		cid, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return diag.Errorf("expected customer id to be valid integer, got %s", v)
		}
		switch {
		case cid == 101 || cid == 102 || cid == 123:
			break //valid
		case cid >= MinCustomerId && cid <= MaxCustomerId && ((cid-MinCustomerId)%CustomerIdMul == 0):
			break // valid
		default:
			return diag.Errorf("customer id %s is not valid", v)
		}
		return nil
	}
}

func validateUID() schema.SchemaValidateDiagFunc {
	return func(i interface{}, path cty.Path) diag.Diagnostics {
		v, ok := i.(string)
		if !ok {
			return diag.Errorf("expected type of user id to be string, got %v", i)
		}
		// Trimming quotes, as in types.StringToUserIdScalar
		uid, err := strconv.ParseInt(strings.Trim(v, `"`), 10, 64)
		if err != nil {
			return diag.Errorf("expected user id to be valid integer, got %s", v)
		}
		if uid < MinUserId || uid > MaxUserId {
			return diag.Errorf("user id %s is not valid", v)
		}
		return nil
	}
}

func validateID() schema.SchemaValidateDiagFunc {
	return validation.ToDiagFunc(validation.StringMatch(idRegex, "expected ID to be valid integer"))
}

func validateStringInSlice(valid []string, ignoreCase bool) schema.SchemaValidateDiagFunc {
	return func(i interface{}, path cty.Path) diag.Diagnostics {
		v, ok := i.(string)
		if !ok {
			return diag.Errorf("expected type of %s to be string", i)
		}

		for _, str := range valid {
			if v == str || (ignoreCase && strings.ToLower(v) == strings.ToLower(str)) {
				return nil
			}
		}

		return diag.Errorf("expected %s to be one of %v, got %s", i, valid, v)
	}
}

func validateTimeDuration(i interface{}, path cty.Path) diag.Diagnostics {
	s := i.(string)
	if _, err := time.ParseDuration(s); err != nil {
		return diag.Diagnostics{diag.Diagnostic{
			Severity:      diag.Error,
			Summary:       "Invalid field",
			Detail:        err.Error(),
			AttributePath: path,
		}}
	}
	return nil
}

func validateTimestamp(i interface{}, path cty.Path) diag.Diagnostics {
	s := i.(string)
	if _, err := time.Parse(time.RFC3339, s); err != nil {
		return diag.Diagnostics{diag.Diagnostic{
			Severity:      diag.Error,
			Summary:       "Invalid field",
			Detail:        err.Error(),
			AttributePath: path,
		}}
	}
	return nil
}

func validateFlags(i interface{}, path cty.Path) diag.Diagnostics {
	if _, err := convertFlags(i.(string)); err != nil {
		return diag.FromErr(err)
	}
	return nil
}

func validateStringIsTimezone(i interface{}, path cty.Path) diag.Diagnostics {
	v, ok := i.(string)
	if !ok {
		return diag.Errorf("expected type of %s to be string", i)
	}

	_, err := time.LoadLocation(v)
	if err != nil {
		return diag.Errorf("%q is not a valid timezone specifier: %s", v, err)
	}
	return nil
}

func validateStringIsJSON(i interface{}, path cty.Path) diag.Diagnostics {
	v, ok := i.(string)
	if !ok {
		return diag.Errorf("expected type of %s to be string", i)
	}

	var j interface{}
	err := json.Unmarshal([]byte(v), &j)
	if err != nil {
		// never echo v: the attribute may be sensitive
		return diag.Diagnostics{{
			Severity:      diag.Error,
			Summary:       "value contains an invalid JSON: " + err.Error(),
			AttributePath: path,
		}}
	}
	return nil
}

// input is a list of comma separated lowercase identifiers which may be negated, e.g. "feature-a,!enable-b"
func convertFlags(s string) (map[string]bool, error) {
	flags := make(map[string]bool)
	if s == "" {
		return flags, nil
	}

	pattern := `^\!?[a-z][0-9a-z-]*$`
	isFlag := regexp.MustCompile(pattern).MatchString

	for _, substr := range strings.Split(s, ",") {
		if !isFlag(substr) {
			return nil, fmt.Errorf("flag %q not match regexp %q", substr, pattern)
		}

		key := strings.Trim(substr, "!")
		value := substr[0] != byte('!')
		flags[key] = value
	}

	return flags, nil
}

// setDatasetOID writes a dataset oid into resource state.
func setDatasetOID(data *schema.ResourceData, id *oid.OID, omitVersion bool) error {
	// Default behavior: always write the current versioned oid.
	if !omitVersion {
		return data.Set("oid", id.String())
	}
	// omit-dataset-oid-version: If it's the first time we're writing this (new resource), then
	// write a version-free oid. If there's already an existing oid, then leave it as is, freezing
	// the version in place, keeping downstream inputs stable.
	if data.Get("oid").(string) == "" {
		id.Version = nil
		return data.Set("oid", id.String())
	}
	return nil
}

// determine whether we expect a new dataset version
func datasetRecomputeOID(d *schema.ResourceDiff) bool {
	// UpdatedKeys covers SetNew calls made earlier in this CustomizeDiff.
	// GetChangedKeysPrefix only sees the diff from config and state, so a
	// provider-default opal_version is invisible there until the SDK merges it.
	if len(d.GetChangedKeysPrefix("")) > 0 || len(d.UpdatedKeys()) > 0 {
		return true
	}

	id, err := oid.NewOID(d.Get("oid").(string))
	if err != nil || id.Version == nil {
		return false
	}

	inputs, ok := d.Get("inputs").(map[string]interface{})
	if ok {
		for _, v := range inputs {
			input, err := oid.NewOID(v.(string))
			if err == nil && input.Version != nil && *input.Version > *id.Version {
				return true
			}
		}
	}
	return false
}

func diffSuppressTimeDuration(k, prv, nxt string, d *schema.ResourceData) bool {
	o, _ := time.ParseDuration(prv)
	n, _ := time.ParseDuration(nxt)
	return o == n
}

// ceilToDays rounds a duration up to the nearest whole number of days
func ceilToDays(d time.Duration) time.Duration {
	if d == 0 {
		return 0
	}
	days := int64(d / (24 * time.Hour))
	if d%(24*time.Hour) != 0 {
		days++
	}
	return time.Duration(days) * 24 * time.Hour
}

func diffSuppressTimeDurationZeroDistinctFromEmpty(k, prv, nxt string, d *schema.ResourceData) bool {
	o, e1 := time.ParseDuration(prv)
	n, e2 := time.ParseDuration(nxt)
	return o == n && e1 == e2 // the e1 == e2 check distinguishes "0" from ""
}

func diffSuppressJSON(k, prv, nxt string, d *schema.ResourceData) bool {
	var prvValue, nxtValue interface{}
	if err := json.Unmarshal([]byte(prv), &prvValue); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(nxt), &nxtValue); err != nil {
		return false
	}
	return reflect.DeepEqual(prvValue, nxtValue)
}

// bareDatasetId strips the OID wrapper from a dataset OID (e.g. "o:::dataset:41036871"),
// returning just the numeric id ("41036871"). Values that aren't a dataset OID (already
// bare, nil, or some other OID type) are returned unchanged.
//
// This exists because a dashboard's stage input.datasetId isn't a typed OID field the way
// dataset references are almost everywhere else in the provider — it's a string inside the
// "stages" JSON blob, so nothing normalizes it on write. The backend stores and returns it
// as a bare id regardless of which form was sent, so a config using the full OID form (e.g.
// from a datastream's .dataset attribute) diffs against state forever. A more structured
// schema for dashboard stages is planned, but this JSON blob will need to keep working for
// existing configs for a while yet.
func bareDatasetId(id *string) *string {
	if id == nil {
		return nil
	}
	if o, err := oid.NewOID(*id); err == nil && o.Type == oid.TypeDataset {
		return &o.Id
	}
	return id
}

// normalizeStageInputDatasetIds rewrites every stage's top-level input[].datasetId to its
// bare numeric form in place, so diffSuppressStageQueryInput can compare it against the
// backend's response. This does not touch inputList[].datasetId, which lives further inside
// the stage's opaque layout blob and is returned as a full OID rather than normalized.
func normalizeStageInputDatasetIds(stages []gql.StageQueryInput) {
	for i := range stages {
		for j := range stages[i].Input {
			stages[i].Input[j].DatasetId = bareDatasetId(stages[i].Input[j].DatasetId)
		}
	}
}

func diffSuppressStageQueryInput(k, prv, nxt string, d *schema.ResourceData) bool {
	prvValue := make([]gql.StageQueryInput, 0)
	nxtValue := make([]gql.StageQueryInput, 0)
	if err := json.Unmarshal([]byte(prv), &prvValue); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(nxt), &nxtValue); err != nil {
		return false
	}
	normalizeStageInputDatasetIds(prvValue)
	normalizeStageInputDatasetIds(nxtValue)
	layoutTransform := cmp.Transformer("layoutStringToMap", func(o types.JsonObject) map[string]interface{} {
		result, _ := o.Map()
		return result
	})
	return cmp.Equal(prvValue, nxtValue, layoutTransform)
}

func diffSuppressParameters(k, prv, nxt string, d *schema.ResourceData) bool {
	prvValue := make([]gql.ParameterSpecInput, 0)
	nxtValue := make([]gql.ParameterSpecInput, 0)
	if err := json.Unmarshal([]byte(prv), &prvValue); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(nxt), &nxtValue); err != nil {
		return false
	}
	return cmp.Equal(prvValue, nxtValue)
}

func diffSuppressParameterValues(k, prv, nxt string, d *schema.ResourceData) bool {
	prvValue := make([]gql.ParameterBindingInput, 0)
	nxtValue := make([]gql.ParameterBindingInput, 0)
	if err := json.Unmarshal([]byte(prv), &prvValue); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(nxt), &nxtValue); err != nil {
		return false
	}
	return cmp.Equal(prvValue, nxtValue)
}

func diffSuppressOIDVersion(k, prv, nxt string, d *schema.ResourceData) bool {
	o, err := oid.NewOID(prv)
	if err != nil {
		return false
	}

	n, err := oid.NewOID(nxt)
	if err != nil {
		return false
	}

	return o.Type == n.Type && o.Id == n.Id
}

// dedentPipeline removes the leading whitespace common to every line of an
// OPAL pipeline, while keeping continuation lines indented relative to the
// verb lines around them.
//
// terraform show renders a multi-line pipeline value as a `<<-EOT` heredoc,
// but doesn't render a shared indent consistently across a pipeline's lines.
// A pipeline where every line carries the same indent, e.g.
//
//	filter column1 = "hello"
//	filter column2 = "world"
//
// comes back out of terraform show with the first line unchanged and every
// later line pushed over further, e.g.
//
//	filter column1 = "hello"
//	    filter column2 = "world"
//
// OPAL parses using the leftmost column of the first line, so it rejects
// that second line as "unexpected spaces". A pipeline with no indentation to
// begin with has nothing for terraform show to mismatch, which is why this
// dedents pipeline text down to column 0 before it reaches state.
func dedentPipeline(s string) string {
	lines := strings.Split(s, "\n")

	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			// Blank lines say nothing about the pipeline's indentation.
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if minIndent < 0 || indent < minIndent {
			minIndent = indent
		}
	}

	if minIndent <= 0 {
		return s
	}

	for i, line := range lines {
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		lines[i] = line[min(indent, minIndent):]
	}
	return strings.Join(lines, "\n")
}

// diffTouchesAny reports whether terraform will actually update any attribute under one of the
// given top-level keys.
//
// It is deliberately expressed the same way terraform's own update decision is. The SDK plans
// an update iff the diff has attributes -- helper/schema/grpc_provider.go, PlanResourceChange:
//
//	if diff == nil || len(diff.Attributes) == 0 {
//	    resp.PlannedState = req.PriorState   // no change; core never calls ApplyResourceChange
//	    return resp, nil
//	}
//
// GetChangedKeysPrefix iterates that same diff.Attributes map, so this predicate is a
// key-scoped form of the same test, over the same data, and cannot disagree with it about
// whether a given attribute is being updated.
//
// Do NOT reach for d.HasChange here. HasChange never consults the diff: ResourceDiff.getChange
// reads "old" from the state level and "new" from a merge over [state, config, diff, newDiff]
// (MultiLevelFieldReader.ReadFieldMerge), so "new" is the raw config value. DiffSuppressFunc
// works by *omitting* the attribute from the diff, so its verdict is invisible to HasChange --
// which means every difference the plan suppresses still reads as a change. dataset.stage
// carries suppressors on pipeline (trailing whitespace) and alias (last stage), and that gap
// made a plan reporting "No changes" still issue one dry-run save per dataset.
//
// TestGateNeverSkipsAValidationRelevantUpdate pins the agreement against the real SDK, so a
// vendored SDK upgrade that moves or redefines the decision fails the build rather than
// silently drifting.
func diffTouchesAny(d *schema.ResourceDiff, keys ...string) bool {
	for _, k := range keys {
		if len(d.GetChangedKeysPrefix(k)) > 0 {
			return true
		}
	}
	// SetNew during this CustomizeDiff is not in diff.Attributes yet. The SDK
	// merges UpdatedKeys into the plan after CustomizeDiff returns, so a
	// provider-default opal_version must count here or the dry run is skipped.
	for _, updated := range d.UpdatedKeys() {
		for _, k := range keys {
			if updated == k || strings.HasPrefix(updated, k+".") {
				return true
			}
		}
	}
	return false
}

// needsDryRunValidation reports whether a plan-time dry-run save is warranted for a resource
// whose validity the backend must confirm when one of validationKeys is updated.
//
// This is the single definition of that gate: the resource CustomizeDiff paths and the tests
// that pin their behaviour both call it, so an edit here cannot leave the tests exercising a
// stale copy of the predicate while still passing.
//
// A create always validates -- there is no prior state to compare against, and an invalid new
// resource should be caught at plan time.
func needsDryRunValidation(d *schema.ResourceDiff, validationKeys []string) bool {
	if d.Id() == "" {
		return true
	}
	return diffTouchesAny(d, validationKeys...)
}

func diffSuppressPipeline(k, prv, nxt string, d *schema.ResourceData) bool {
	prvTrimmed := strings.TrimRightFunc(prv, unicode.IsSpace)
	nxtTrimmed := strings.TrimRightFunc(nxt, unicode.IsSpace)
	return prvTrimmed == nxtTrimmed
}

func diffSuppressWorkspace(_, _, _ string, _ *schema.ResourceData) bool {
	return true
}

var link = regexp.MustCompile("(^[A-Za-z])|_([A-Za-z])")

var matchFirstCap = regexp.MustCompile("(.)([A-Z][a-z]+)")
var matchAllCap = regexp.MustCompile("([a-z0-9])([A-Z])")

func snakeCased(rawSlice interface{}) []string {
	var snakeCased []string

	switch reflect.TypeOf(rawSlice).Kind() {
	case reflect.Slice:
		stringsSlice := reflect.ValueOf(rawSlice)
		for i := 0; i < stringsSlice.Len(); i++ {
			stringRaw := stringsSlice.Index(i)
			var stringParsed string
			if stringer, ok := stringRaw.Interface().(fmt.Stringer); ok {
				stringParsed = stringer.String()
			} else if stringRaw.CanConvert(stringType) {
				stringParsed = stringRaw.Convert(stringType).String()
			}
			snakeCased = append(snakeCased, toSnake(stringParsed))
		}
	default:
		panic("validateEnums only accepts slice of stringers or types convertible to string")
	}

	return snakeCased
}

// take list of stringers which represent camel cased enums, compare
// against a snake case input
func validateEnums(stringerSlice interface{}) schema.SchemaValidateDiagFunc {
	return validateStringInSlice(snakeCased(stringerSlice), true)
}

func diffSuppressEnums(k, prv, nxt string, d *schema.ResourceData) bool {
	return toSnake(prv) == toSnake(nxt)
}

func describeEnums(stringerSlice interface{}, desc string) string {
	enums := snakeCased(stringerSlice)
	for i, e := range enums {
		enums[i] = fmt.Sprintf("`%s`", e)
	}
	return fmt.Sprintf("%s Accepted values: %s", desc, strings.Join(enums, ", "))
}

// convert to snake case
func toSnake(str string) string {
	s := matchFirstCap.ReplaceAllString(str, "${1}_${2}")
	s = matchAllCap.ReplaceAllString(s, "${1}_${2}")
	return strings.ToLower(s)
}

// convert to camel case
func toCamel(str string) string {
	return link.ReplaceAllStringFunc(str, func(s string) string {
		return strings.ToUpper(strings.Replace(s, "_", "", -1))
	})
}

// toCamelLower is like toCamel but lowercases the first character,
// producing camelCase instead of PascalCase. Use for enum types whose
// GraphQL values start with a lowercase letter (e.g. MetricType).
func toCamelLower(str string) string {
	s := toCamel(str)
	if len(s) == 0 {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func boolPtr(b bool) *bool {
	return &b
}

func intPtr(i int) *int {
	return &i
}

func stringPtr(s string) *string {
	return &s
}

func maybeString(val any, ok bool) string {
	if val == nil || !ok {
		return ""
	}
	str, is := val.(string)
	if !is {
		return ""
	}
	return str
}

func maybeOID(val any, ok bool) *oid.OID {
	ms := maybeString(val, ok)
	if ms == "" {
		return nil
	}
	ret, err := oid.NewOID(ms)
	if err != nil {
		//	It's a string but not an oid? Shouldn't have passed validation.
		panic(err)
	}
	return ret
}

func validateDatasetName() schema.SchemaValidateDiagFunc {
	return validation.ToDiagFunc(validation.All(
		validation.StringLenBetween(1, MaxNameLength),
		validation.StringDoesNotContainAny(InvalidObjectNameChars),
	))
}

func validateDatastreamName() schema.SchemaValidateDiagFunc {
	return validateDatasetName()
}

func validateReferenceTableName() schema.SchemaValidateDiagFunc {
	return validateDatasetName()
}

func asPointer[T any](val T) *T {
	return &val
}

func sliceContains[T comparable](slice []T, val T) bool {
	for _, v := range slice {
		if v == val {
			return true
		}
	}
	return false
}

// sliceExclude returns a new slice with the specified elements filtered out
func sliceExclude[T comparable](slice []T, exclude ...T) []T {
	result := make([]T, 0, len(slice))
	for _, v := range slice {
		if !sliceContains(exclude, v) {
			result = append(result, v)
		}
	}
	return result
}

func concatenateDiagnosticsToStr(diags diag.Diagnostics) string {
	messages := make([]string, len(diags))
	for i, d := range diags {
		messages[i] = d.Summary
	}
	return strings.Join(messages, ", ")
}
