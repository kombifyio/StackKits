pid=
sql() { mariadb --defaults-extra-file="$work/client.cnf" --default-character-set=utf8mb4 -N -B --raw "$@"; }
# A server for this step alone: no network, no events, no binary log.
start() {
  data=$1
  shift
  mariadbd --user=mysql --datadir="$data" --socket=/tmp/mariadb.sock --pid-file=/tmp/mariadb.pid \
    --skip-networking --event-scheduler=OFF --skip-log-bin --skip-slave-start --tmpdir="$work/tmp" --max-allowed-packet=1G "$@" &
  pid=$!
  until sql -e 'SELECT 1' >/dev/null 2>&1; do
    jobs -r -p | grep -qx "$pid" || stop "MariaDB does not start on the ${data##*/} database"
    sleep 0.5
  done
}
shut() {
  sql -e "$*SHUTDOWN"
  wait "$pid"
  pid=
}
halt() { [ -z "$pid" ] || gosu mysql kill -9 "$pid"; }
# The accounts as statements: every role, then every user, then what each may
# do. The new server keeps the system tables it was installed with, and the
# account of this step is on neither side.
others="NOT (User = 'mariadb.sys' AND Host = 'localhost') AND User <> '$(cat "$work/account" 2>/dev/null || true)'"
accounts() {
  sql -e "SELECT CONCAT('CREATE OR REPLACE ROLE ', QUOTE(User), ';') FROM mysql.user WHERE is_role = 'Y' AND User <> 'PUBLIC' ORDER BY BINARY User"
  sql -e "SELECT CONCAT(QUOTE(User), '@', QUOTE(Host)) FROM mysql.user WHERE is_role = 'N' AND $others ORDER BY BINARY User, BINARY Host" >"$work/users"
  while IFS= read -r account; do
    sql -e "SHOW CREATE USER $account" </dev/null | sed 's/^CREATE USER /CREATE OR REPLACE USER /; s/$/;/'
  done <"$work/users"
  sql -e "SELECT IF(User = 'PUBLIC', User, QUOTE(User)) FROM mysql.user WHERE is_role = 'Y' ORDER BY BINARY User" >>"$work/users"
  while IFS= read -r account; do
    sql -e "SHOW GRANTS FOR $account" </dev/null | sed 's/$/;/'
  done <"$work/users"
}
# Every account, database, row and object of the server, to compare both
# versions. A row is the SHA-256 of its values, a table the SHA-256 of its
# sorted rows. A row that cannot be hashed ends the move.
contents() {
  accounts >"$work/accounts"
  # An installed server can hold one proxy grant twice.
  echo "accounts|$(LC_ALL=C sort -u "$work/accounts" | wc -l)|$(LC_ALL=C sort -u "$work/accounts" | sha256sum | cut -d ' ' -f 1)"
  user="NOT IN ('information_schema', 'performance_schema', 'mysql', 'sys')"
  sql <<SQL
SELECT CONCAT_WS('|', 'database', SCHEMA_NAME, DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME $user ORDER BY BINARY SCHEMA_NAME;
SELECT CONCAT_WS('|', 'object', TABLE_TYPE, TABLE_SCHEMA, TABLE_NAME, COALESCE(ENGINE, ''), COALESCE(TABLE_COLLATION, ''), COALESCE(AUTO_INCREMENT, '')) FROM information_schema.TABLES WHERE TABLE_SCHEMA $user ORDER BY BINARY TABLE_SCHEMA, BINARY TABLE_NAME;
SELECT CONCAT_WS('|', 'column', TABLE_SCHEMA, TABLE_NAME, ORDINAL_POSITION, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COALESCE(COLLATION_NAME, ''), COALESCE(COLUMN_DEFAULT, '-'), EXTRA) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA $user ORDER BY BINARY TABLE_SCHEMA, BINARY TABLE_NAME, ORDINAL_POSITION;
SELECT CONCAT_WS('|', 'index', TABLE_SCHEMA, TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX, COLUMN_NAME, NON_UNIQUE, INDEX_TYPE, COALESCE(SUB_PART, '')) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA $user ORDER BY BINARY TABLE_SCHEMA, BINARY TABLE_NAME, BINARY INDEX_NAME, SEQ_IN_INDEX;
SELECT CONCAT_WS('|', 'constraint', TABLE_SCHEMA, TABLE_NAME, CONSTRAINT_NAME, CONSTRAINT_TYPE) FROM information_schema.TABLE_CONSTRAINTS WHERE TABLE_SCHEMA $user ORDER BY BINARY TABLE_SCHEMA, BINARY TABLE_NAME, BINARY CONSTRAINT_NAME, CONSTRAINT_TYPE;
SELECT CONCAT_WS('|', 'reference', CONSTRAINT_SCHEMA, TABLE_NAME, CONSTRAINT_NAME, REFERENCED_TABLE_NAME, UPDATE_RULE, DELETE_RULE) FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA $user ORDER BY BINARY CONSTRAINT_SCHEMA, BINARY TABLE_NAME, BINARY CONSTRAINT_NAME;
SELECT CONCAT_WS('|', 'routine', ROUTINE_TYPE, ROUTINE_SCHEMA, ROUTINE_NAME, DEFINER, SHA2(ROUTINE_DEFINITION, 256)) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA $user ORDER BY BINARY ROUTINE_SCHEMA, BINARY ROUTINE_NAME, ROUTINE_TYPE;
SELECT CONCAT_WS('|', 'trigger', TRIGGER_SCHEMA, EVENT_OBJECT_TABLE, TRIGGER_NAME, ACTION_TIMING, EVENT_MANIPULATION, DEFINER, SHA2(ACTION_STATEMENT, 256)) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA $user ORDER BY BINARY TRIGGER_SCHEMA, BINARY TRIGGER_NAME;
SELECT CONCAT_WS('|', 'event', EVENT_SCHEMA, EVENT_NAME, DEFINER, STATUS, SHA2(EVENT_DEFINITION, 256)) FROM information_schema.EVENTS WHERE EVENT_SCHEMA $user ORDER BY BINARY EVENT_SCHEMA, BINARY EVENT_NAME;
SELECT CONCAT_WS('|', 'view', TABLE_SCHEMA, TABLE_NAME, DEFINER, SECURITY_TYPE) FROM information_schema.VIEWS WHERE TABLE_SCHEMA $user ORDER BY BINARY TABLE_SCHEMA, BINARY TABLE_NAME;
SQL
  sql >"$work/tables" <<SQL
SET SESSION group_concat_max_len = 67108864;
SELECT CONCAT(c.TABLE_SCHEMA, '.', c.TABLE_NAME, CHAR(9), CONCAT('\`', REPLACE(c.TABLE_SCHEMA, '\`', '\`\`'), '\`.\`', REPLACE(c.TABLE_NAME, '\`', '\`\`'), '\`'), CHAR(9),
  'SHA2(CONCAT(', GROUP_CONCAT(CONCAT('IF(\`', REPLACE(c.COLUMN_NAME, '\`', '\`\`'), '\` IS NULL,''N'',SHA2(CAST(\`', REPLACE(c.COLUMN_NAME, '\`', '\`\`'), '\` AS BINARY),256))') ORDER BY c.ORDINAL_POSITION SEPARATOR ','), '),256)')
FROM information_schema.COLUMNS c JOIN information_schema.TABLES t USING (TABLE_SCHEMA, TABLE_NAME)
WHERE t.TABLE_TYPE = 'BASE TABLE' AND c.TABLE_SCHEMA $user GROUP BY c.TABLE_SCHEMA, c.TABLE_NAME ORDER BY BINARY c.TABLE_SCHEMA, BINARY c.TABLE_NAME;
SQL
  while IFS=$'\t' read -r label table row; do
    rows=$(sql -e "SELECT COUNT(*) FROM $table" </dev/null)
    digest=$(printf "SET time_zone = '+00:00';\nSELECT %s FROM %s;\n" "$row" "$table" | sql --quick | awk 'length($0) != 64 {exit 1} {print}' | LC_ALL=C sort -T "$work/tmp" | sha256sum | cut -d ' ' -f 1)
    echo "table|$label|$rows|$digest"
  done <"$work/tables"
}
