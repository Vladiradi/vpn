#!/bin/sh
set -eu

TEST_DIR=$(CDPATH= cd "$(dirname "$0")" && pwd)
RUN_SCRIPT="$TEST_DIR/../run.sh"
RESTORE_SCRIPT="$TEST_DIR/../restore-verify.sh"
TMP_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/vpn-backup-test.XXXXXX")
trap 'rm -rf "$TMP_ROOT"' EXIT HUP INT TERM

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_equal() {
  expected=$1
  actual=$2
  message=$3
  [ "$expected" = "$actual" ] || fail "$message (expected $expected, got $actual)"
}

count_backups() {
  directory=$1
  label=$2
  count=0
  for file in "$directory"/${label}_*.sql.gz; do
    [ -e "$file" ] || continue
    count=$((count + 1))
  done
  echo "$count"
}

MOCK_BIN="$TMP_ROOT/bin"
mkdir -p "$MOCK_BIN"

cat > "$MOCK_BIN/pg_dump" <<'MOCK'
#!/bin/sh
set -eu
user=
database=
output=
while [ "$#" -gt 0 ]; do
  case "$1" in
    -U) user=$2; shift 2 ;;
    -d) database=$2; shift 2 ;;
    --file=*) output=${1#--file=}; shift ;;
    *) shift ;;
  esac
done
printf '%s|%s|%s\n' "$user" "$database" "$PGPASSWORD" >> "$PG_DUMP_LOG"
if [ "${FAIL_DATABASE:-}" = "$database" ]; then
  exit 1
fi
[ -n "$output" ] || exit 2
printf '%s\n' "-- dump for $database" > "$output"
MOCK

cat > "$MOCK_BIN/psql" <<'MOCK'
#!/bin/sh
set -eu
target=
mode=unknown
while [ "$#" -gt 0 ]; do
  case "$1" in
    --dbname=*) target=${1#--dbname=} ;;
    --command=*) mode=check ;;
    --file=*) mode=restore ;;
  esac
  shift
done
printf '%s|%s|%s|%s|%s\n' \
  "$PGUSER" "$PGDATABASE" "$PGPASSWORD" "$mode" "$target" >> "$PSQL_LOG"
if [ "$mode" = check ]; then
  printf '0\n'
fi
MOCK

chmod +x "$MOCK_BIN/pg_dump" "$MOCK_BIN/psql"
PATH="$MOCK_BIN:$PATH"
export PATH

PG_DUMP_LOG="$TMP_ROOT/pg-dump.log"
PSQL_LOG="$TMP_ROOT/psql.log"
export PG_DUMP_LOG PSQL_LOG
: > "$PG_DUMP_LOG"
: > "$PSQL_LOG"

BACKUP_ROOT="$TMP_ROOT/backups"
run_backup() {
  BACKUP_DIR="$BACKUP_ROOT" \
  RETAIN_COUNT=1 \
  PGHOST=postgres \
  PGUSER=service_role \
  PGPASSWORD=service_secret \
  PGDATABASE=vpn_service \
  ADMIN_PGUSER=admin_role \
  ADMIN_PGPASSWORD=admin_secret \
  ADMIN_PGDATABASE=vpn_admin \
  sh "$RUN_SCRIPT" backup
}

run_backup
assert_equal 1 "$(count_backups "$BACKUP_ROOT" vpn_service)" "service backup was not created"
assert_equal 1 "$(count_backups "$BACKUP_ROOT" vpn_admin)" "admin backup was not created"

EXPECTED_LOG="$TMP_ROOT/expected.log"
printf '%s\n' \
  'service_role|vpn_service|service_secret' \
  'admin_role|vpn_admin|admin_secret' > "$EXPECTED_LOG"
cmp -s "$EXPECTED_LOG" "$PG_DUMP_LOG" || fail "dumps did not use separate service/admin credentials"

for label in vpn_service vpn_admin; do
  for file in "$BACKUP_ROOT"/${label}_*.sql.gz; do
    gzip -t "$file"
    payload=$(gzip -dc "$file")
    case "$payload" in
      *"-- dump for $label"*) ;;
      *) fail "unexpected dump payload in $file" ;;
    esac
  done
done

sleep 1
run_backup
assert_equal 1 "$(count_backups "$BACKUP_ROOT" vpn_service)" "service retention is not independent"
assert_equal 1 "$(count_backups "$BACKUP_ROOT" vpn_admin)" "admin retention is not independent"
echo "ok - dual backups, credentials, gzip output, and retention"

BACKUP_ROOT="$TMP_ROOT/failure-backups"
: > "$PG_DUMP_LOG"
if FAIL_DATABASE=vpn_admin run_backup; then
  fail "backup unexpectedly succeeded after the admin pg_dump failure"
fi
assert_equal 1 "$(count_backups "$BACKUP_ROOT" vpn_service)" "successful service dump was discarded"
assert_equal 0 "$(count_backups "$BACKUP_ROOT" vpn_admin)" "failed admin dump left a final archive"
for file in "$BACKUP_ROOT"/.vpn_*; do
  [ ! -e "$file" ] || fail "failed admin dump left a temporary file"
done
echo "ok - failed admin dump returns nonzero and cleans temporary files"

printf '%s\n' '-- admin restore' | gzip > "$TMP_ROOT/admin.sql.gz"
printf '%s\n' '-- service restore' | gzip > "$TMP_ROOT/service.sql.gz"

run_restore() {
  source=$1
  file=$2
  target=$3
  BACKUP_SOURCE="$source" \
  PGHOST=postgres \
  PGUSER=service_role \
  PGPASSWORD=service_secret \
  PGDATABASE=vpn_service \
  ADMIN_PGUSER=admin_role \
  ADMIN_PGPASSWORD=admin_secret \
  ADMIN_PGDATABASE=vpn_admin \
  sh "$RESTORE_SCRIPT" "$file" "$target"
}

: > "$PSQL_LOG"
run_restore admin "$TMP_ROOT/admin.sql.gz" vpn_admin_restore_verify
printf '%s\n' \
  'admin_role|vpn_admin|admin_secret|check|vpn_admin_restore_verify' \
  'admin_role|vpn_admin|admin_secret|restore|vpn_admin_restore_verify' > "$EXPECTED_LOG"
cmp -s "$EXPECTED_LOG" "$PSQL_LOG" || fail "admin restore did not use only admin credentials"

: > "$PSQL_LOG"
run_restore service "$TMP_ROOT/service.sql.gz" vpn_service_restore_verify
printf '%s\n' \
  'service_role|vpn_service|service_secret|check|vpn_service_restore_verify' \
  'service_role|vpn_service|service_secret|restore|vpn_service_restore_verify' > "$EXPECTED_LOG"
cmp -s "$EXPECTED_LOG" "$PSQL_LOG" || fail "service restore did not use only service credentials"
echo "ok - explicit admin and service restore sources use separate credentials"

: > "$PSQL_LOG"
if run_restore '' "$TMP_ROOT/admin.sql.gz" vpn_admin_restore_verify; then
  fail "restore unexpectedly succeeded without an explicit source"
fi
[ ! -s "$PSQL_LOG" ] || fail "restore without a source contacted PostgreSQL"
if run_restore service "$TMP_ROOT/service.sql.gz" vpn_admin; then
  fail "restore unexpectedly targeted the other configured production database"
fi
[ ! -s "$PSQL_LOG" ] || fail "unsafe restore target contacted PostgreSQL"
echo "ok - restore rejects missing source and configured production targets"
