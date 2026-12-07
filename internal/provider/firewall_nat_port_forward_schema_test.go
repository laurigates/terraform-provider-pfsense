package provider

import (
	"context"
	"testing"

	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_nat_port_forward"
)

// The server sets created_by, created_time, updated_by and updated_time. The
// schema must not offer them as inputs or default them, or every live port
// forward plans a change on import and a create fails with an inconsistent
// result. These values come from scripts/patch_spec.py; a regeneration that
// loses the patch fails here.

func TestPortForwardServerSetFieldsAreComputedOnly(t *testing.T) {
	attrs := resource_firewall_nat_port_forward.FirewallNatPortForwardResourceSchema(context.Background()).Attributes

	type flags struct{ computed, optional, required, hasDefault bool }
	read := func(name string) flags {
		switch a := attrs[name].(type) {
		case rschema.StringAttribute:
			return flags{a.Computed, a.Optional, a.Required, a.Default != nil}
		case rschema.Int64Attribute:
			return flags{a.Computed, a.Optional, a.Required, a.Default != nil}
		default:
			t.Fatalf("%s: unexpected attribute type %T", name, a)
			return flags{}
		}
	}

	for _, name := range []string{"created_by", "created_time", "updated_by", "updated_time"} {
		if f := read(name); !f.computed || f.optional || f.required || f.hasDefault {
			t.Errorf("%s = %+v, want computed only with no default", name, f)
		}
	}
}

func TestPortForwardCreatedFieldsKeepState(t *testing.T) {
	attrs := resource_firewall_nat_port_forward.FirewallNatPortForwardResourceSchema(context.Background()).Attributes

	if len(attrs["created_by"].(rschema.StringAttribute).PlanModifiers) == 0 {
		t.Error("created_by has no plan modifier; it would plan as unknown on every update")
	}
	if len(attrs["created_time"].(rschema.Int64Attribute).PlanModifiers) == 0 {
		t.Error("created_time has no plan modifier; it would plan as unknown on every update")
	}
	// The updated_* pair changes with every write and must be recomputed.
	if len(attrs["updated_by"].(rschema.StringAttribute).PlanModifiers) != 0 {
		t.Error("updated_by keeps its state value; the API changes it on every update")
	}
	if len(attrs["updated_time"].(rschema.Int64Attribute).PlanModifiers) != 0 {
		t.Error("updated_time keeps its state value; the API changes it on every update")
	}
}
