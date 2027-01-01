# terraform-provider-pfsense

[![CI](https://github.com/laurigates/terraform-provider-pfsense/actions/workflows/ci.yml/badge.svg)](https://github.com/laurigates/terraform-provider-pfsense/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/laurigates/terraform-provider-pfsense)](https://github.com/laurigates/terraform-provider-pfsense/releases)

A Terraform and OpenTofu provider for pfSense firewall aliases, filter rules and
NAT. It talks to the [pfSense REST API v2](https://pfrest.org/) package
(`pfSense-pkg-RESTAPI`), which must be installed on the firewall.

> **Early release (0.x).** Only `pfsense_firewall_alias` has an acceptance test
> against a real pfSense; the other resources are covered by unit tests. Try
> changes on a test firewall first, and read each plan before applying it.

## Quick start

Create an API key under **System → REST API → Keys**, then:

```sh
export PFSENSE_HOST=https://192.168.1.1
export PFSENSE_API_KEY=<key>
```

```hcl
terraform {
  required_providers {
    pfsense = {
      source  = "laurigates/pfsense"
      version = "~> 0.3"
    }
  }
}

provider "pfsense" {
  insecure = true # accept pfSense's default self-signed certificate
}

resource "pfsense_firewall_alias" "web_ports" {
  name    = "web_ports"
  type    = "port"
  descr   = "HTTP + HTTPS"
  address = ["80", "443"]
}

resource "pfsense_firewall_rule" "allow_web" {
  type             = "pass"
  interface        = ["lan"]
  ipprotocol       = "inet"
  protocol         = "tcp"
  source           = "lan"
  destination      = "any"
  destination_port = pfsense_firewall_alias.web_ports.name
  descr            = "Allow LAN hosts to reach the web"
}
```

Then run `terraform init` and `terraform plan`.

Changes reach the running firewall as soon as each resource is applied. Set
`apply_immediately = false` on a resource to stage its change instead.

## Resources and data sources

| Name | Manages | Import by |
|---|---|---|
| [`pfsense_firewall_alias`](docs/resources/firewall_alias.md) | Host, network and port aliases | name or `id` |
| [`pfsense_firewall_rule`](docs/resources/firewall_rule.md) | Filter rules | `tracker:<n>` or `id` |
| [`pfsense_firewall_nat_port_forward`](docs/resources/firewall_nat_port_forward.md) | Port forwards | `associated_rule_id` or `id` |
| [`pfsense_firewall_nat_outbound_mapping`](docs/resources/firewall_nat_outbound_mapping.md) | Outbound NAT mappings | `id` |
| [`pfsense_firewall_nat_one_to_one_mapping`](docs/resources/firewall_nat_one_to_one_mapping.md) | 1:1 NAT mappings | `id` |
| [`pfsense_firewall_aliases`](docs/data-sources/firewall_aliases.md) (data source) | Reads all aliases | |

A pfSense `id` is a position in a list, so it changes when an earlier object is
deleted. Aliases, rules and most port forwards are tracked by a stable field
instead. Outbound and 1:1 mappings have none: after deleting one outside
Terraform, check the plan before applying.

To adopt an existing firewall, start from
[`examples/import-aliases`](examples/import-aliases/main.tf) and adjust it until
the plan shows imports only.

## Documentation

| Page | Covers |
|---|---|
| [Provider configuration](docs/index.md) | `host`, `api_key`, `insecure` and their environment variables |
| [Code generation](contributing/CODEGEN.md) | How the provider is generated from the OpenAPI spec, and running a local build |
| [Testing](contributing/TESTING.md) | Unit tests, and acceptance tests on a disposable VM |
| [Releasing](contributing/RELEASING.md) | release-please, GoReleaser and the registry |

## Development

Needs Go (version in [`go.mod`](go.mod)) and [just](https://just.systems).

```sh
just build
just lint
just test
```
