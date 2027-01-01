# Code generation

The schemas and models under `internal/provider/*/` are generated from the
pfSense REST API v2 OpenAPI spec. The API client, CRUD helpers and natural-key
lookups in `internal/provider/*.go` are hand-written.

## Regenerating

Install the generators at the versions CI pins (both are HashiCorp tech
previews):

```sh
go install github.com/hashicorp/terraform-plugin-codegen-openapi/cmd/tfplugingen-openapi@v0.3.0
go install github.com/hashicorp/terraform-plugin-codegen-framework/cmd/tfplugingen-framework@v0.4.1
just generate
```

CI regenerates the code and fails on any difference from the committed files.

## Spec preprocessing

`spec/openapi.json` is the spec as served by the API
(`GET /api/v2/schema/openapi`), re-serialized through `json.dump`: the raw
file uses `\/` escapes, which are valid JSON but fail in the generator's YAML
parser.

`scripts/flatten_spec.py` writes `spec/openapi.flattened.json`, working around
two things `tfplugingen-openapi` cannot read:

1. **`allOf` composition.** Every response is `allOf [Success, {data: <Model>}]`
   and every create body is `allOf [<Model>, {required: […]}]`. The script
   resolves the `$ref`s and merges each `allOf` into one object schema.
2. **`oneOf: [integer, string]` on `id` parameters.** Simplified to `integer`.

`scripts/patch_spec.py` then adjusts the generated provider spec, for example
making `id` computed and adding `apply_immediately`. Its header lists every
patch and the reason for it.

## Response envelope

API responses are wrapped in `{code, status, response_id, message, data}`.
`generator_config.yml` ignores those fields for resources, and `Client.Do` in
`internal/provider/client.go` unwraps them. The `pfsense_firewall_aliases` data
source keeps `data` as its schema.

## Object ids

A pfSense `id` is an object's position in the config array, so deleting one
object renumbers those after it. Where the API has a stable field, the provider
keys on that and looks the current `id` up before each read, update and delete:

| Resource | Key |
|---|---|
| `pfsense_firewall_alias` | `name` |
| `pfsense_firewall_rule` | `tracker` |
| `pfsense_firewall_nat_port_forward` | `associated_rule_id`, when it is set and not `pass` |
| `pfsense_firewall_nat_outbound_mapping`, `pfsense_firewall_nat_one_to_one_mapping` | none, positional `id` only |

## Running a local build

```sh
just build
just devrc                   # writes examples/dev.tfrc for this checkout
cd examples/import-aliases   # or examples/data-source
TF_CLI_CONFIG_FILE=../dev.tfrc PFSENSE_HOST=https://<box> PFSENSE_API_KEY=<key> tofu plan
```

With `dev_overrides`, skip `tofu init` and plan directly. `examples/dev.tfrc`
is gitignored because it holds absolute paths. Configs that mirror a real
network go in `examples/local/`, also gitignored.
