package observe

import (
	"strings"
	"testing"

	"github.com/hashicorp/go-cty/cty"
)

func TestValidateStringIsJSONDoesNotEchoValue(t *testing.T) {
	diags := validateStringIsJSON(`{"routing_key": hunter2`, cty.GetAttrPath("fragments"))
	if !diags.HasError() {
		t.Fatal("expected an error")
	}
	if strings.Contains(diags[0].Summary+diags[0].Detail, "hunter2") {
		t.Errorf("diagnostic leaks the value: %q", diags[0].Summary)
	}
	if len(diags[0].AttributePath) == 0 {
		t.Error("diagnostic does not name the attribute")
	}
	if validateStringIsJSON(`{"a": 1}`, nil).HasError() {
		t.Error("valid JSON rejected")
	}
}
