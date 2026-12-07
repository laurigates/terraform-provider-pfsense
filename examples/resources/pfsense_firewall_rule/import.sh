# A firewall rule is imported by the rule's pfSense object id, its position
# (index) in the config array, or by its tracker with the `tracker:` prefix.
# The tracker survives renumbering when other rules are deleted or reordered;
# read it with GET /api/v2/firewall/rules (the `tracker` field).
terraform import pfsense_firewall_rule.allow_web 3
terraform import pfsense_firewall_rule.allow_web tracker:1700000001
# After import the resource keys on the tracker, so a later renumbering finds
# the rule in the list endpoint.
