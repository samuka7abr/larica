#!/bin/sh
# Creates an order on the local environment and prints the link of its page, and
# the link of the page that makes another one.
set -eu
cd "$(dirname "$0")/.."

set -a
. ./.env
set +a

customer=${CUSTOMER:-alice}
token=$(go run ./cmd/token -customer "$customer")
# Far from the restaurant, so that the trip is worth watching.
order=$(curl --silent --show-error --fail-with-body http://localhost:8080/orders \
	--header "Authorization: Bearer $token" \
	--header "Idempotency-Key: demo-$(date +%s)-$$" \
	--header 'Content-Type: application/json' \
	--data '{
		"restaurant_id": "burger-house",
		"items": [{"menu_item_id": "classic-burger", "quantity": 1}],
		"dropoff": {"address": "Praça da Sé, 1", "latitude": -23.5489, "longitude": -46.6237}
	}') || {
	echo "$order" >&2
	exit 1
}
id=$(printf '%s' "$order" | sed -n 's/^{"id":"\([^"]*\)".*/\1/p')
if [ -z "$id" ]; then
	echo "no order ID in: $order" >&2
	exit 1
fi
# What follows the # stays in the browser.
# On stderr: whoever reads stdout gets only the link of the order.
echo "To choose from the menu yourself: http://localhost:8082/tracking/#token=$token" >&2
echo "http://localhost:8082/tracking/#order=$id&token=$token"
