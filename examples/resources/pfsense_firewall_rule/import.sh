# Firewall rules are imported by their pfSense object id, the rule's position
# (index) in the config array. Read the id with GET /api/v2/firewall/rule?id=N;
# the rule list endpoint hangs on some pfSense builds. After import the
# resource keys on the rule's stable `tracker`, so a later renumbering finds
# the rule by scanning single rules outward from the stored id.
terraform import pfsense_firewall_rule.allow_web 3
