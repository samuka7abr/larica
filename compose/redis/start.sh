#!/bin/sh
# Starts Redis with a password. Nothing is written to disk: it only has the
# last position of each driver, and may lose it at any time.
set -eu

# Also read by redis-cli. Redis takes an empty password as no password at all.
: "${REDISCLI_AUTH:?is empty}"

# The configuration goes through stdin to keep the password out of "ps".
exec docker-entrypoint.sh redis-server - <<EOF
save ""
appendonly no
requirepass "$REDISCLI_AUTH"
EOF
