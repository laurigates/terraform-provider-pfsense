# Changelog

## [0.1.3](https://github.com/laurigates/terraform-provider-pfsense/compare/v0.1.2...v0.1.3) (2026-12-06)


### Bug Fixes

* **alias:** key aliases on name so a renumbered id is never overwritten ([#32](https://github.com/laurigates/terraform-provider-pfsense/issues/32)) ([404f2cc](https://github.com/laurigates/terraform-provider-pfsense/commit/404f2cc814c10cf924739c62733e69818aeb6861))

## [0.1.2](https://github.com/laurigates/terraform-provider-pfsense/compare/v0.1.1...v0.1.2) (2026-07-22)


### Continuous Integration

* catch untracked files in the codegen drift gate ([#17](https://github.com/laurigates/terraform-provider-pfsense/issues/17)) ([4b5d32a](https://github.com/laurigates/terraform-provider-pfsense/commit/4b5d32aefdeea28ba491ab85ce9285e47a0784c0))

## [0.1.1](https://github.com/laurigates/terraform-provider-pfsense/compare/v0.1.0...v0.1.1) (2026-07-22)


### Bug Fixes

* include registry manifest.json in the signed SHA256SUMS ([#13](https://github.com/laurigates/terraform-provider-pfsense/issues/13)) ([c7d260f](https://github.com/laurigates/terraform-provider-pfsense/commit/c7d260f09e6241a5cfbaa59c04a4539a99e74080))

## 0.1.0 (2026-07-15)


### Features

* apply_immediately staging attribute on firewall resources ([#5](https://github.com/laurigates/terraform-provider-pfsense/issues/5)) ([c983b20](https://github.com/laurigates/terraform-provider-pfsense/commit/c983b20ea40ccdcc3d6a54e16e3877d2321eee38))
* firewall_rule resource ([#7](https://github.com/laurigates/terraform-provider-pfsense/issues/7)) ([a928220](https://github.com/laurigates/terraform-provider-pfsense/commit/a9282207487da4fd08184971f37fbe0ead4102bc))
* NAT resources (port_forward, outbound, one_to_one) ([#8](https://github.com/laurigates/terraform-provider-pfsense/issues/8)) ([a10f685](https://github.com/laurigates/terraform-provider-pfsense/commit/a10f6857d5d33f9893638cc7decb140e225f6358))
* Terraform/OpenTofu provider for the pfSense REST API v2 ([21aa133](https://github.com/laurigates/terraform-provider-pfsense/commit/21aa133a45365278b861a85f6cbab2cc2418801f))


### Bug Fixes

* **release:** bump minor not major for feat while in 0.x ([#4](https://github.com/laurigates/terraform-provider-pfsense/issues/4)) ([517525c](https://github.com/laurigates/terraform-provider-pfsense/commit/517525cd455d9f770f37b2a215c2296db6619cd1))
