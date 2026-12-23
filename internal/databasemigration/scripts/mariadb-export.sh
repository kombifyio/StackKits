[ -s "$old/ibdata1" ] && [ -d "$old/mysql" ] || stop "the volume holds no MariaDB data"
[ -z "$(find "$old" -type l | head -n 1)" ] || stop "the database keeps files outside its volume"
require_space "$old"
before=$(sha256sum "$old/ibdata1" "$old/ib_logfile0" "$old/aria_log_control")
say "copying the MariaDB $OLD_SERIES data"
rm -rf "$work"
mkdir "$work" "$work/tmp"
cp -a "$old" "$work/old"
unchanged() { [ "$(sha256sum "$old/ibdata1" "$old/ib_logfile0" "$old/aria_log_control")" = "$before" ] || stop "MariaDB wrote to its data during the $1"; }
unchanged copy
# This step signs in with an account of its own that exists in the copy only.
random() { od -An -tx1 -N "$1" /dev/urandom | tr -d ' \n'; }
account=stackkit_move_$(random 8)
password=$(random 24)
echo "$account" >"$work/account"
printf '[client]\nsocket=/tmp/mariadb.sock\nuser=%s\npassword=%s\n' "$account" "$password" >"$work/client.cnf"
printf "%s;\n" "CREATE USER '$account'@'localhost' IDENTIFIED BY '$password'" \
  "GRANT ALL PRIVILEGES ON *.* TO '$account'@'localhost' WITH GRANT OPTION" \
  "INSERT INTO mysql.proxies_priv (Host, User, Proxied_host, Proxied_user, With_grant, Grantor) VALUES ('localhost', '$account', '%', '', 1, '')" \
  "FLUSH PRIVILEGES" >"$work/tmp/init.sql"
others="NOT (User = 'mariadb.sys' AND Host = 'localhost') AND User <> '$account'"
chown -R mysql:mysql "$work"
chmod 711 "$work"
start "$work/old" --init-file="$work/tmp/init.sql"
[ "$(sql -e "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA NOT IN ('information_schema', 'performance_schema', 'mysql', 'sys') AND TABLE_TYPE NOT IN ('BASE TABLE', 'VIEW')")" = 0 ] || stop "a table keeps its history or is a sequence, which this move does not carry over"
[ "$(sql -e 'SELECT (SELECT COUNT(*) FROM mysql.plugin) + (SELECT COUNT(*) FROM mysql.func) + (SELECT COUNT(*) FROM mysql.servers)')" = 0 ] || stop "the server has its own plugins, functions or linked servers, which this move does not carry over"
[ -z "$(sql -e 'XA RECOVER')" ] || stop "a prepared transaction is still open"
mapfile -t databases < <(sql -e "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN ('information_schema', 'performance_schema', 'mysql', 'sys') ORDER BY BINARY SCHEMA_NAME")
[ "${#databases[@]}" -gt 0 ] || stop "the server holds no database of an application"
say "exporting every database"
contents >"$work/contents.old"
grep '^CREATE OR REPLACE ' "$work/accounts" >"$work/accounts.sql"
grep -v '^CREATE OR REPLACE ' "$work/accounts" >"$work/grants.sql"
mariadb-dump --defaults-extra-file="$work/client.cnf" --default-character-set=utf8mb4 --max-allowed-packet=1G --single-transaction --quick --routines --triggers --events --hex-blob --databases -- "${databases[@]}" >"$work/dump.sql"
tail -n 1 "$work/dump.sql" | grep -q '^-- Dump completed' || stop "the export is incomplete"
shut
unchanged export
if [ -e "$old/.my-healthcheck.cnf" ]; then cp -p "$old/.my-healthcheck.cnf" "$work/healthcheck.cnf"; fi
rm -rf "$work/old"
sync
touch "$work/exported"
say "export complete"
