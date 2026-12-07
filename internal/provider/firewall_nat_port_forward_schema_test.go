package provider

import (
	"context"
	"testing"

	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_nat_port_forward"
)

// The server sets created_by, created_time, updated_by and updated_time. The
// schema must not offer them as inputs or default them, or every live object
// plans a change on import and a create fails with an inconsistent result.
// These values come from scripts/patch_spec.py; a regeneration that loses the
// patch fails here.

// assertServerSetFields checks the four audit fields of a resource schema:
// computed only with no default, the created_* pair keeping its state value on
// update and the updated_* pair recomputed.
func assertServerSetFields(t *testing.T, attrs map[string]rschema.Attribute) {
	t.Helper()

	type flags struct {
		computed, optional, required, hasDefault bool
		planModifiers                            int
	}
	read := func(name string) flags {
		switch a := attrs[name].(type) {
		case rschema.StringAttribute:
			return flags{a.Computed, a.Optional, a.Required, a.Default != nil, len(a.PlanModifiers)}
		case rschema.Int64Attribute:
			return flags{a.Computed, a.Optional, a.Required, a.Default != nil, len(a.PlanModifiers)}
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
	for _, name := range []string{"created_by", "created_time"} {
		if read(name).planModifiers == 0 {
			t.Errorf("%s has no plan modifier; it would plan as unknown on every update", name)
		}
	}
	for _, name := range []string{"updated_by", "updated_time"} {
		if read(name).planModifiers != 0 {
			t.Errorf("%s keeps its state value; the API changes it on every update", name)
		}
	}
}

func TestPortForwardServerSetFields(t *testing.T) {
	assertServerSetFields(t, resource_firewall_nat_port_forward.FirewallNatPortForwardResourceSchema(context.Background()).Attributes)
}
