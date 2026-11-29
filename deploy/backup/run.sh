#!/bin/sh
set -eu

BACKUP_DIR="${BACKUP_DIR:-/backups}"
RETAIN_COUNT="${RETAIN_COUNT:-7}"
PGHOST="${PGHOST:-postgres}"
PGUSER="${PGUSER:-vpn_service}"
PGPASSWORD="${PGPASSWORD:-}"
PGDATABASE="${PGDATABASE:-vpn_service}"
ADMIN_PGUSER="${ADMIN_PGUSER:-vpn_admin}"
ADMIN_PGPASSWORD="${ADMIN_PGPASSWORD:-}"
ADMIN_PGDATABASE="${ADMIN_PGDATABASE:-vpn_admin}"

case "$RETAIN_COUNT" in
  ''|*[!0-9]*)
    echo "RETAIN_COUNT must be a positive integer" >&2
    exit 2
    ;;
esac
if [ "$RETAIN_COUNT" -lt 1 ]; then
  echo "RETAIN_COUNT must be a positive integer" >&2
  exit 2
fi

umask 077
mkdir -p "$BACKUP_DIR"

backup_database() (
  LABEL=$1
  USER=$2
  PASSWORD=$3
  DATABASE=$4
  FILE="$BACKUP_DIR/${LABEL}_${TIMESTAMP}.sql.gz"
  TEMP_SQL=$(mktemp "$BACKUP_DIR/.${LABEL}_${TIMESTAMP}.XXXXXX")
  TEMP_GZ="${TEMP_SQL}.gz"

  trap 'rm -f "$TEMP_SQL" "$TEMP_GZ"' EXIT
  trap 'exit 1' HUP INT TERM

  if [ -e "$FILE" ]; then
    echo "Backup already exists: $FILE" >&2
    exit 1
  fi

  echo "[$(date -Iseconds)] Starting backup: $FILE"
  # Keep pg_dump out of a pipeline so its failure cannot be hidden by gzip.
  PGPASSWORD="$PASSWORD" pg_dump -h "$PGHOST" -U "$USER" -d "$DATABASE" --clean --if-exists --file="$TEMP_SQL"
  gzip -c "$TEMP_SQL" > "$TEMP_GZ"
  gzip -t "$TEMP_GZ"
  mv "$TEMP_GZ" "$FILE"
  rm -f "$TEMP_SQL"
  trap - EXIT HUP INT TERM

  # Rotate each database independently only after its new backup is verified.
  ls -1t "$BACKUP_DIR"/${LABEL}_*.sql.gz | tail -n +$((RETAIN_COUNT + 1)) | while read -r old; do
    echo "[$(date -Iseconds)] Removing old backup: $old"
    rm -f "$old"
  done

  echo "[$(date -Iseconds)] Backup done: $FILE"
)

run_backup() {
  TIMESTAMP=$(date +%Y%m%d_%H%M%S)
  backup_database vpn_service "$PGUSER" "$PGPASSWORD" "$PGDATABASE"
  backup_database vpn_admin "$ADMIN_PGUSER" "$ADMIN_PGPASSWORD" "$ADMIN_PGDATABASE"
}

if [ "${1:-}" = "backup" ]; then
  run_backup
  exit 0
fi

# Default container mode: run once, then schedule via cron.
SCHEDULE="${SCHEDULE:-0 3 * * *}"
run_backup

echo "$SCHEDULE /backup/run.sh backup" | crontab -
exec crond -f
