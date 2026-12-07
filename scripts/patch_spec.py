#!/usr/bin/env python3
"""Patch provider-code-spec.json after tfplugingen-openapi.

Post-processing steps the generator cannot express from the OpenAPI spec:

1. The pfSense object `id` comes from the read operation's required query
   parameter, so the generator marks it computed_optional. It is assigned by
   the API on create (a config array index) and must never be user-set —
   flip it to pure computed.

2. Inject an `apply_immediately` attribute into every resource. pfSense stages
   config changes and applies them separately (POST /api/v2/.../apply). This
   attribute (default true) drives whether the shared CRUD helper applies the
   change to the running firewall after each create/update/delete. It is not in
   the API model schema — it controls client behaviour — so it is injected here
   rather than generated.

3. Firewall rules: accept what the API returns on read, so existing rules
   import without a diff. The API's write model allows only pass/block/reject
   and requires ipprotocol, but rules made in the GUI can be floating `match`
   rules and can have no ipprotocol. `type` also accepts "match" and
   `ipprotocol` becomes optional; a write the API rejects still fails at apply.
   `tracker` is pfSense's identifier, never user-set: it becomes pure
   computed and keeps its state value on update, since the API never changes
   it.

4. NAT port forwards and firewall rules: the server sets created_by,
   created_time, updated_by and updated_time and never accepts them, but the
   generated schema makes them optional with a "@unknown IP (API)" default for
   the two *_by fields. Every live object then plans a change on import and a
   create fails with an inconsistent result. They become pure computed; the
   created_* pair keeps its state value on update because the API never
   changes it, the updated_* pair is recomputed on every change.

5. Firewall rules: `direction` has a static default "any", but the API returns
   null for every non-floating rule. The default is dropped so an omitted
   `direction` matches a live null.
"""

import json
from pathlib import Path

SPEC = Path(__file__).resolve().parent.parent / "provider-code-spec.json"

APPLY_IMMEDIATELY_ATTR = {
    "name": "apply_immediately",
    "bool": {
        "computed_optional_required": "computed_optional",
        "default": {"static": True},
        "description": (
            "Whether to apply the staged change to the running firewall "
            "immediately after this resource is created, updated, or deleted. "
            "Defaults to true. Set to false to batch multiple changes and apply "
            "them separately."
        ),
    },
}


RULE_TYPE_ONE_OF = 'stringvalidator.OneOf(\n"pass",\n"block",\n"reject",\n)'
RULE_TYPE_ONE_OF_READ = 'stringvalidator.OneOf(\n"pass",\n"block",\n"reject",\n"match",\n)'

USE_STATE_FOR_UNKNOWN_INT64 = {
    "custom": {
        "imports": [
            {
                "path": "github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
            }
        ],
        "schema_definition": "int64planmodifier.UseStateForUnknown()",
    }
}


USE_STATE_FOR_UNKNOWN_STRING = {
    "custom": {
        "imports": [
            {
                "path": "github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
            }
        ],
        "schema_definition": "stringplanmodifier.UseStateForUnknown()",
    }
}

# attribute -> (type key, whether the API never changes it after create)
SERVER_SET_FIELDS = {
    "created_by": ("string", True),
    "created_time": ("int64", True),
    "updated_by": ("string", False),
    "updated_time": ("int64", False),
}


def patch_server_set_fields(resource_name, attrs):
    """Make the server-set audit fields computed-only (NAT port forward, rule)."""
    for attr in attrs:
        if attr["name"] not in SERVER_SET_FIELDS:
            continue
        kind, immutable = SERVER_SET_FIELDS[attr["name"]]
        body = attr[kind]
        if body["computed_optional_required"] != "computed":
            body["computed_optional_required"] = "computed"
            body.pop("default", None)
            body.pop("validators", None)
            print(f"{resource_name}.{attr['name']} -> computed")
        if immutable:
            keep = USE_STATE_FOR_UNKNOWN_STRING if kind == "string" else USE_STATE_FOR_UNKNOWN_INT64
            mods = body.setdefault("plan_modifiers", [])
            if keep not in mods:
                mods.append(keep)
                print(f"{resource_name}.{attr['name']} -> UseStateForUnknown")


def patch_firewall_rule(attrs):
    patch_server_set_fields("firewall_rule", attrs)
    for attr in attrs:
        if attr["name"] == "direction":
            body = attr["string"]
            if "default" in body:
                del body["default"]
                print("firewall_rule.direction -> no default")
        elif attr["name"] == "type":
            for v in attr["string"].get("validators", []):
                if v["custom"]["schema_definition"] == RULE_TYPE_ONE_OF:
                    v["custom"]["schema_definition"] = RULE_TYPE_ONE_OF_READ
                    print("firewall_rule.type -> also accepts match")
        elif attr["name"] == "ipprotocol":
            if attr["string"]["computed_optional_required"] == "required":
                attr["string"]["computed_optional_required"] = "optional"
                print("firewall_rule.ipprotocol -> optional")
        elif attr["name"] == "tracker":
            if attr["int64"]["computed_optional_required"] != "computed":
                attr["int64"]["computed_optional_required"] = "computed"
                attr["int64"].pop("validators", None)
                print("firewall_rule.tracker -> computed")
            mods = attr["int64"].setdefault("plan_modifiers", [])
            if USE_STATE_FOR_UNKNOWN_INT64 not in mods:
                mods.append(USE_STATE_FOR_UNKNOWN_INT64)
                print("firewall_rule.tracker -> UseStateForUnknown")


def main():
    spec = json.loads(SPEC.read_text())
    for resource in spec.get("resources", []):
        attrs = resource["schema"]["attributes"]
        if resource["name"] == "firewall_rule":
            patch_firewall_rule(attrs)
        elif resource["name"] == "firewall_nat_port_forward":
            patch_server_set_fields("firewall_nat_port_forward", attrs)

        for attr in attrs:
            if attr["name"] != "id":
                continue
            for kind, body in attr.items():
                if isinstance(body, dict) and "computed_optional_required" in body:
                    body["computed_optional_required"] = "computed"
                    print(f"{resource['name']}.id ({kind}) -> computed")

        if not any(a["name"] == "apply_immediately" for a in attrs):
            attrs.append(APPLY_IMMEDIATELY_ATTR)
            print(f"{resource['name']}.apply_immediately -> injected (default true)")

    SPEC.write_text(json.dumps(spec, indent=2, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
