#!/bin/sh
# Creates one database and one user per service. Runs once, on an empty volume.
# Each user can connect only to its own database.
set -eu

for service in $SERVICES; do
	upper=$(printf '%s' "$service" | tr '[:lower:]' '[:upper:]')
	password=$(printenv "${upper}_DB_PASSWORD")

	psql -v ON_ERROR_STOP=1 -v name="$service" -v password="$password" \
		--username "$POSTGRES_USER" --dbname postgres <<-'SQL'
			CREATE USER :"name" WITH PASSWORD :'password';
			CREATE DATABASE :"name" OWNER :"name";
			REVOKE ALL ON DATABASE :"name" FROM PUBLIC;
		SQL
done

# Services have no business in the maintenance databases either.
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres <<-'SQL'
	REVOKE CONNECT ON DATABASE postgres, template1 FROM PUBLIC;
SQL
