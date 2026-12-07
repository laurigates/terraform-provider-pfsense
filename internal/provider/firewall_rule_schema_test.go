package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_rule"
)

// The rule schema must accept what the API returns for rules made in the GUI,
// so they import without a diff. These values come from scripts/patch_spec.py;
// a regeneration that loses the patch fails here.

func TestFirewallRuleTypeAcceptsMatch(t *testing.T) {
	ctx := context.Background()
	attr := resource_firewall_rule.FirewallRuleResourceSchema(ctx).Attributes["type"].(rschema.StringAttribute)
	for _, v := range []string{"pass", "block", "reject", "match"} {
		var bad bool
		for _, val := range attr.Validators {
			resp := &validator.StringResponse{}
			val.ValidateString(ctx, validator.StringRequest{Path: path.Root("type"), ConfigValue: types.StringValue(v)}, resp)
			bad = bad || resp.Diagnostics.HasError()
		}
		if bad {
			t.Errorf("type %q rejected", v)
		}
	}
}

func TestFirewallRuleIpprotocolOptional(t *testing.T) {
	attr := resource_firewall_rule.FirewallRuleResourceSchema(context.Background()).Attributes["ipprotocol"].(rschema.StringAttribute)
	if attr.Required || !attr.Optional {
		t.Errorf("ipprotocol Required=%v Optional=%v, want optional", attr.Required, attr.Optional)
	}
}

func TestFirewallRuleTrackerKeepsState(t *testing.T) {
	attr := resource_firewall_rule.FirewallRuleResourceSchema(context.Background()).Attributes["tracker"].(rschema.Int64Attribute)
	if len(attr.PlanModifiers) == 0 {
		t.Error("tracker has no plan modifier; it would plan as unknown on every update")
	}
	if !attr.Computed || attr.Optional || attr.Required {
		t.Errorf("tracker Computed=%v Optional=%v Required=%v, want computed only", attr.Computed, attr.Optional, attr.Required)
	}
}

func TestFirewallRuleServerSetFields(t *testing.T) {
	assertServerSetFields(t, resource_firewall_rule.FirewallRuleResourceSchema(context.Background()).Attributes)
}

// The API returns direction null for every non-floating rule, so a default
// would plan a change on each imported rule.
func TestFirewallRuleDirectionHasNoDefault(t *testing.T) {
	attr := resource_firewall_rule.FirewallRuleResourceSchema(context.Background()).Attributes["direction"].(rschema.StringAttribute)
	if attr.Default != nil {
		t.Error("direction has a default; an omitted direction must match a live null")
	}
	if !attr.Optional || !attr.Computed {
		t.Errorf("direction Optional=%v Computed=%v, want optional and computed", attr.Optional, attr.Computed)
	}
}
