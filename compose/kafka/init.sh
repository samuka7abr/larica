#!/bin/sh
# Creates the topics. Safe to run again: existing topics are left alone.
set -eu

while read -r topic; do
	/opt/kafka/bin/kafka-topics.sh --bootstrap-server "$BOOTSTRAP_SERVER" \
		--create --if-not-exists --topic "$topic" \
		--partitions 3 --replication-factor 1 </dev/null
done <"$TOPICS_FILE"
