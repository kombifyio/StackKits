# Shared by every step of a guided database move. A step runs as root in a
# container without network. The live volume is mounted read-only at
# /stackkit/old, the new one at /stackkit/new.
#
# Only say() reaches the caller. Everything else goes to a log that ends with
# the container: a database error can quote rows, and rows never leave here.
old=/stackkit/old new=/stackkit/new work=/stackkit/new/stackkit-upgrade
log=/tmp/stackkit-move.log
exec 3>&1 >"$log" 2>&1
umask 077
say() { printf 'stackkit-db: %s\n' "$*" >&3; }
# Exit 20 is a finished comparison that differs, every other failure is 10.
stop() { say "$1"; exit "${2:-10}"; }
finish() {
  rc=$?
  trap - EXIT
  [ $rc != 0 ] || return 0
  halt || true
  code=$(grep -oE 'ERROR: +[0-9A-Z]{5}|ERROR [0-9]+ \([0-9A-Z]{5}\)' "$log" | tail -n 1) || true
  [ -z "$code" ] || say "the database answered $code"
  rm -rf "$work"
  [ $rc = 20 ] || rc=10
  exit $rc
}
trap finish EXIT
# The copy of the prior data, its export and the new database are on the disk
# at the same time.
require_space() {
  need=$(($(du -sk "$1" | cut -f 1) * 3 + 262144))
  free=$(df -Pk "$new" | tail -n 1 | awk '{print $4}')
  [ "$free" -ge "$need" ] || stop "the move needs $((need / 1024)) MB of free disk space, $((free / 1024)) MB are free"
}
same_contents() {
  [ -s "$work/contents.old" ] && [ -s "$work/contents.new" ] || stop "a side of the comparison is empty"
  diff "$work/contents.old" "$work/contents.new" >/dev/null || stop "the new database differs from the old one" 20
}
# Counts of the equal comparison, for the signed record.
result() {
  databases=$(grep -c '^database|' "$work/contents.new") || true
  tables=$(grep -c '^table|' "$work/contents.new") || true
  rows=$(awk -F '|' '/^table\|/ {rows += $(NF - 1)} END {printf "%.0f", rows}' "$work/contents.new")
  say "result databases=$databases tables=$tables rows=$rows"
}
