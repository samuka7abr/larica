#!/bin/sh
# Generates .env with random local secrets. Existing values are kept, so it is
# safe to run after pulling a change that needs a new variable.
set -eu

file=${1:-.env}
umask 077
touch "$file"

for name in \
	POSTGRES_PASSWORD \
	ORDER_DB_PASSWORD \
	PAYMENT_DB_PASSWORD \
	RESTAURANT_DB_PASSWORD \
	DELIVERY_DB_PASSWORD \
	NOTIFICATION_DB_PASSWORD \
	REDIS_PASSWORD \
	GRAFANA_ADMIN_PASSWORD \
	JWT_SECRET; do
	if ! grep -q "^$name=" "$file"; then
		value=$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')
		printf '%s=%s\n' "$name" "$value" >>"$file"
	fi
done
