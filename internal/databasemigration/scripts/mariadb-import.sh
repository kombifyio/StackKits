[ -e "$work/exported" ] || stop "the export is incomplete"
# The options the official image installs a new server with.
mariadb-install-db --user=mysql --datadir="$work/new" --rpm --auth-root-authentication-method=normal --cross-bootstrap --skip-test-db \
  --old-mode='UTF8_IS_UTF8MB3' --default-time-zone=SYSTEM --enforce-storage-engine= --skip-log-bin --expire-logs-days=0 \
  --loose-innodb_buffer_pool_load_at_startup=0 --loose-innodb_buffer_pool_dump_at_shutdown=0
start "$work/new" --init-file="$work/tmp/init.sql"
[ "$(sql -e "SELECT SUBSTRING_INDEX(VERSION(), '.', 2)")" = "$NEW_SERIES" ] || stop "the new image is not MariaDB $NEW_SERIES"
say "importing into MariaDB $NEW_SERIES"
mariadb-tzinfo-to-sql --skip-write-binlog /usr/share/zoneinfo | sql --database=mysql
# No account a new server is installed with stays: root has no password there.
# The prior accounts come first, since an object may name one as its definer,
# and their grants last, since a grant may name an object.
sql -e "SELECT CONCAT('DROP USER ', QUOTE(User), '@', QUOTE(Host), ';') FROM mysql.user WHERE is_role = 'N' AND $others" | sql
sql --binary-mode <"$work/accounts.sql"
sql --binary-mode <"$work/dump.sql"
sql --binary-mode <"$work/grants.sql"
# Outside a condition, so that a check that cannot run ends the move too.
check=$(mariadb-check --defaults-extra-file="$work/client.cnf" --all-databases --check --silent)
[ -z "$(printf '%s' "$check" | tr -d ' \t\r\n')" ] || stop "a table of the new database is damaged"
say "comparing every table with MariaDB $OLD_SERIES"
contents >"$work/contents.new"
same_contents
shut
# Once more with its own settings: it must open and admit an account before it
# becomes the database. Then the account of this move goes.
start "$work/new"
[ "$(sql -e "SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN ('information_schema', 'performance_schema', 'mysql', 'sys')")" = "$(grep -c '^database|' "$work/contents.old")" ] || stop "a database is missing after a restart"
account=$(cat "$work/account")
shut "DROP USER '$account'@'localhost';"
result
if [ -e "$work/healthcheck.cnf" ]; then mv "$work/healthcheck.cnf" "$work/new/.my-healthcheck.cnf"; fi
shopt -s dotglob
mv "$work"/new/* "$new"/
chown mysql:mysql "$new"
chmod 755 "$new"
sync
rm -rf "$work"
sync
say "MariaDB $NEW_SERIES is ready"
