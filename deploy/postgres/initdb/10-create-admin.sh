#!/bin/sh
set -eu

: "${POSTGRES_USER:?set POSTGRES_USER}"
: "${POSTGRES_DB:?set POSTGRES_DB}"
: "${ADMIN_POSTGRES_USER:?set ADMIN_POSTGRES_USER}"
: "${ADMIN_POSTGRES_PASSWORD:?set ADMIN_POSTGRES_PASSWORD}"
: "${ADMIN_POSTGRES_DB:?set ADMIN_POSTGRES_DB}"

validate_identifier() {
  name=$1
  value=$2

  case "$value" in
    ''|*[!A-Za-z0-9_]*|[0-9]*)
      echo "$name must start with a letter or underscore and contain only ASCII letters, digits, and underscores" >&2
      exit 64
      ;;
  esac
  if [ "${#value}" -gt 63 ]; then
    echo "$name must be at most 63 characters" >&2
    exit 64
  fi
}

validate_identifier POSTGRES_USER "$POSTGRES_USER"
validate_identifier POSTGRES_DB "$POSTGRES_DB"
validate_identifier ADMIN_POSTGRES_USER "$ADMIN_POSTGRES_USER"
validate_identifier ADMIN_POSTGRES_DB "$ADMIN_POSTGRES_DB"

if [ "$ADMIN_POSTGRES_USER" = "$POSTGRES_USER" ]; then
  echo "ADMIN_POSTGRES_USER must differ from POSTGRES_USER" >&2
  exit 64
fi
if [ "$ADMIN_POSTGRES_DB" = "$POSTGRES_DB" ]; then
  echo "ADMIN_POSTGRES_DB must differ from POSTGRES_DB" >&2
  exit 64
fi

# The official PostgreSQL entrypoint runs this script only for a new data volume.
# quote_ident/quote_literal keep the generated statements safe; psql variables
# keep the password out of the command line and shell-expanded SQL.
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  --set=admin_user="$ADMIN_POSTGRES_USER" \
  --set=admin_password="$ADMIN_POSTGRES_PASSWORD" \
  --set=admin_db="$ADMIN_POSTGRES_DB" <<'SQL'
SELECT 'CREATE ROLE ' || quote_ident(:'admin_user')
       || ' LOGIN PASSWORD ' || quote_literal(:'admin_password')
WHERE NOT EXISTS (
  SELECT FROM pg_catalog.pg_roles WHERE rolname = :'admin_user'
) \gexec

SELECT 'CREATE DATABASE ' || quote_ident(:'admin_db')
       || ' OWNER ' || quote_ident(:'admin_user')
WHERE NOT EXISTS (
  SELECT FROM pg_catalog.pg_database WHERE datname = :'admin_db'
) \gexec
SQL
