# Firewall aliases are imported by name (preferred) or by their pfSense `id`.
#
# The id is the alias's *position* in the pfSense config array, so deleting an
# alias renumbers every alias after it. The provider keys aliases on their
# unique name: before each read, update and delete it checks that the alias at
# the stored id still has that name and, if it moved, finds its current id.
# Importing by name avoids depending on the position at all.

terraform import pfsense_firewall_alias.web_ports web_ports

# Or by the current id:
#   curl -s -H "X-API-Key: $PFSENSE_API_KEY" \
#     "$PFSENSE_HOST/api/v2/firewall/aliases" | jq '.data[] | {id, name, type}'
#   terraform import pfsense_firewall_alias.web_ports 0
