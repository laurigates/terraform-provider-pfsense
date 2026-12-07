# Port forwards are imported by their associated_rule_id (preferred) or by
# their pfSense `id`.
#
# The id is the port forward's *position* in the pfSense config array, so
# deleting a port forward renumbers every one after it. The provider keys a
# port forward on its generated associated_rule_id: before each read, update
# and delete it checks that the port forward at the stored id still has that
# value and, if it moved, finds its current id. Importing by associated_rule_id
# avoids depending on the position at all. A port forward whose
# associated_rule_id is empty or "pass" has no unique key and is addressed by
# id only.

terraform import pfsense_firewall_nat_port_forward.https_to_web nat_5f3a1c2b4d6e70.12345678

# Or by the current id (the order shown under Firewall > NAT > Port Forward):
#   curl -s -H "X-API-Key: $PFSENSE_API_KEY" \
#     "$PFSENSE_HOST/api/v2/firewall/nat/port_forwards" | jq '.data[] | {id, associated_rule_id, descr}'
#   terraform import pfsense_firewall_nat_port_forward.https_to_web 0
