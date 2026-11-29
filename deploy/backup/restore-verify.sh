#!/bin/sh
set -eu

usage() {
  echo "Usage: BACKUP_SOURCE=service|admin $0 BACKUP_FILE EMPTY_TARGET_DATABASE" >&2
  echo "The source selects PGUSER/PGPASSWORD/PGDATABASE or their ADMIN_PG* equivalents." >&2
}

if [ "$#" -ne 2 ]; then
  usage
  exit 64
fi

BACKUP_FILE=$1
TARGET_DATABASE=$2
BACKUP_SOURCE="${BACKUP_SOURCE:-}"

case "$BACKUP_SOURCE" in
  service)
    SOURCE_DATABASE="${PGDATABASE:-}"
    RESTORE_USER="${PGUSER:-}"
    RESTORE_PASSWORD="${PGPASSWORD:-}"
    OTHER_DATABASE="${ADMIN_PGDATABASE:-}"
    ;;
  admin)
    SOURCE_DATABASE="${ADMIN_PGDATABASE:-}"
    RESTORE_USER="${ADMIN_PGUSER:-}"
    RESTORE_PASSWORD="${ADMIN_PGPASSWORD:-}"
    OTHER_DATABASE="${PGDATABASE:-}"
    ;;
  *)
    echo "BACKUP_SOURCE must be explicitly set to service or admin" >&2
    usage
    exit 64
    ;;
esac

if [ -z "$BACKUP_FILE" ] || [ -z "$TARGET_DATABASE" ]; then
  usage
  exit 64
fi
if [ -z "$SOURCE_DATABASE" ] || [ -z "$RESTORE_USER" ]; then
  echo "The selected backup source requires a database name and user" >&2
  exit 64
fi
if [ "$TARGET_DATABASE" = "$SOURCE_DATABASE" ] || { [ -n "$OTHER_DATABASE" ] && [ "$TARGET_DATABASE" = "$OTHER_DATABASE" ]; }; then
  echo "Refusing to restore into a configured source/current database: $TARGET_DATABASE" >&2
  exit 1
fi

# Use only the selected role for both the emptiness check and the restore.
PGUSER=$RESTORE_USER
PGPASSWORD=$RESTORE_PASSWORD
PGDATABASE=$SOURCE_DATABASE
export PGUSER PGPASSWORD PGDATABASE
case "$TARGET_DATABASE" in
  *"="*|postgres://*|postgresql://*)
    echo "The target must be a plain database name, not a connection string" >&2
    exit 64
    ;;
esac
if [ ! -f "$BACKUP_FILE" ] || [ ! -r "$BACKUP_FILE" ]; then
  echo "Backup file is missing or unreadable: $BACKUP_FILE" >&2
  exit 1
fi

# Test the complete gzip stream before opening a restore session.
gzip -t "$BACKUP_FILE"

# A new PostgreSQL database has a public schema but no user schemas or objects.
EMPTY_CHECK_SQL="
SELECT
  (SELECT count(*) FROM pg_catalog.pg_namespace
   WHERE nspname NOT LIKE 'pg\_%'
     AND nspname NOT IN ('information_schema', 'public'))
+ (SELECT count(*) FROM pg_catalog.pg_class AS c
   JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace
   WHERE n.nspname = 'public')
+ (SELECT count(*) FROM pg_catalog.pg_proc AS p
   JOIN pg_catalog.pg_namespace AS n ON n.oid = p.pronamespace
   WHERE n.nspname = 'public')
+ (SELECT count(*) FROM pg_catalog.pg_type AS t
   JOIN pg_catalog.pg_namespace AS n ON n.oid = t.typnamespace
   WHERE n.nspname = 'public');
"

if ! OBJECT_COUNT=$(psql -X -v ON_ERROR_STOP=1 --dbname="$TARGET_DATABASE" \
  --tuples-only --no-align --command="$EMPTY_CHECK_SQL"); then
  echo "Target database is missing or inaccessible: $TARGET_DATABASE" >&2
  exit 1
fi
case "$OBJECT_COUNT" in
  ''|*[!0-9]*)
    echo "Could not validate that target database is empty: $TARGET_DATABASE" >&2
    exit 1
    ;;
esac
if [ "$OBJECT_COUNT" -ne 0 ]; then
  echo "Refusing to restore into nonempty target database: $TARGET_DATABASE" >&2
  exit 1
fi

umask 077
TEMP_SQL=$(mktemp "${TMPDIR:-/tmp}/vpn-restore.XXXXXX")
trap 'rm -f "$TEMP_SQL"' EXIT
trap 'exit 1' HUP INT TERM

# Decompress separately so a gzip failure cannot be hidden by psql.
gzip -dc "$BACKUP_FILE" > "$TEMP_SQL"

echo "Restoring $BACKUP_FILE into empty target database: $TARGET_DATABASE"
psql -X -v ON_ERROR_STOP=1 --single-transaction --dbname="$TARGET_DATABASE" --file="$TEMP_SQL"
echo "Restore verification completed successfully: $TARGET_DATABASE"
