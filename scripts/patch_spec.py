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


def patch_firewall_rule(attrs):
    for attr in attrs:
        if attr["name"] == "type":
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
