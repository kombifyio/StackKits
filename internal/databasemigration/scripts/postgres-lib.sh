export PGHOST=/tmp PGDATABASE=postgres PGTZ=UTC
private="-c listen_addresses= -c unix_socket_directories=/tmp"
psql() { command psql -XAtq -v ON_ERROR_STOP=1 -v VERBOSITY=sqlstate "$@"; }
server() { gosu postgres pg_ctl -s -w -t 86400 -l "$work/server.log" -D "$@"; }
# Start the server on a private copy for this step alone: any local user of
# this container, no worker processes, no archiving.
private_server() {
  server "$1" -o "$private -c hba_file=$work/trust.conf -c archive_mode=off -c max_parallel_workers_per_gather=0 -c max_parallel_maintenance_workers=0" start
}
halt() { for data in "$work/old" "$work/new"; do [ ! -e "$data/postmaster.pid" ] || server "$data" -m immediate stop; done; }
data_directory() { if [ "$2" -ge 18 ]; then echo "$1/$2/docker"; else echo "$1"; fi; }
# Every role, setting, row, sequence and object of the cluster, to compare both
# versions. Objects an extension owns come with the extension's own version.
contents() {
  psql -c "SELECT 'role', rolname, rolsuper, rolinherit, rolcreaterole, rolcreatedb, rolbypassrls, rolcanlogin, rolreplication, rolconnlimit, md5(rolpassword) FROM pg_authid WHERE rolname !~ '^pg_' ORDER BY rolname COLLATE \"C\""
  psql -c "SELECT DISTINCT 'member', r.rolname COLLATE \"C\", m.rolname COLLATE \"C\" FROM pg_auth_members a JOIN pg_roles r ON r.oid = a.roleid JOIN pg_roles m ON m.oid = a.member ORDER BY 2, 3"
  psql -c "SELECT 'setting', coalesce(d.datname, ''), coalesce(r.rolname, ''), s.setconfig FROM pg_db_role_setting s LEFT JOIN pg_database d ON d.oid = s.setdatabase LEFT JOIN pg_roles r ON r.oid = s.setrole ORDER BY d.datname COLLATE \"C\", r.rolname COLLATE \"C\""
  dbs=$(psql -c "SELECT datname FROM pg_database WHERE datallowconn ORDER BY datname COLLATE \"C\"")
  while IFS= read -r db; do
    echo "database|$db"
    PGDATABASE=$db psql <<'SQL'
CREATE TEMP VIEW s AS SELECT oid, nspname FROM pg_namespace WHERE nspname !~ '^pg_' AND nspname <> 'information_schema';
CREATE TEMP VIEW x AS SELECT classid, objid FROM pg_depend WHERE deptype = 'e';
SELECT 'properties', pg_encoding_to_char(encoding), datcollate, datctype, datconnlimit, pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database();
SELECT 'schema', nspname, pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname !~ '^pg_' AND nspname <> 'information_schema' ORDER BY nspname COLLATE "C";
SELECT 'extension', extname FROM pg_extension ORDER BY extname COLLATE "C";
SELECT 'owner', relkind, relispopulated, nspname, relname, pg_get_userbyid(relowner) FROM pg_class JOIN s ON s.oid = relnamespace WHERE relkind IN ('r', 'p', 'v', 'm', 'S', 'f') ORDER BY nspname COLLATE "C", relname COLLATE "C";
SELECT 'columns', nspname, relname, count(*), md5(string_agg(format('%s %s %s %s', attname, format_type(atttypid, atttypmod), attnotnull, coalesce(pg_get_expr(adbin, adrelid), '')), ',' ORDER BY attnum)) FROM pg_class JOIN s ON s.oid = relnamespace JOIN pg_attribute ON attrelid = pg_class.oid AND attnum > 0 AND NOT attisdropped LEFT JOIN pg_attrdef ON adrelid = attrelid AND adnum = attnum WHERE relkind IN ('r', 'p') GROUP BY nspname, relname ORDER BY nspname COLLATE "C", relname COLLATE "C";
SELECT format('SELECT ''table'', %L, count(*), sum(hashtextextended((t.*)::text, 0)) FROM ONLY %I.%I t', nspname || '.' || relname, nspname, relname) FROM pg_class JOIN s ON s.oid = relnamespace WHERE relkind = 'r' ORDER BY nspname COLLATE "C", relname COLLATE "C" \gexec
SELECT format('SELECT ''materialized'', %L, count(*) FROM %I.%I', nspname || '.' || relname, nspname, relname) FROM pg_class JOIN s ON s.oid = relnamespace WHERE relkind = 'm' AND relispopulated ORDER BY nspname COLLATE "C", relname COLLATE "C" \gexec
SELECT 'sequence', schemaname, sequencename, last_value, start_value, increment_by FROM pg_sequences ORDER BY schemaname COLLATE "C", sequencename COLLATE "C";
SELECT 'row security', count(*) FILTER (WHERE relrowsecurity), count(*) FILTER (WHERE relforcerowsecurity) FROM pg_class;
SELECT 'large objects', count(*), sum(hashtextextended(oid::text || md5(lo_get(oid)), 0)) FROM pg_largeobject_metadata;
SELECT 'policies', count(*) FROM pg_policy;
SELECT 'triggers', count(*) FROM pg_trigger WHERE NOT tgisinternal;
SELECT 'views', count(*) FROM pg_class JOIN s ON s.oid = relnamespace WHERE relkind IN ('v', 'm') AND NOT EXISTS (SELECT FROM x WHERE classid = 'pg_class'::regclass AND objid = pg_class.oid);
SELECT 'functions', count(*) FROM pg_proc JOIN s ON s.oid = pronamespace WHERE NOT EXISTS (SELECT FROM x WHERE classid = 'pg_proc'::regclass AND objid = pg_proc.oid);
SELECT 'types', count(*) FROM pg_type JOIN s ON s.oid = typnamespace WHERE typtype IN ('d', 'e', 'r') AND NOT EXISTS (SELECT FROM x WHERE classid = 'pg_type'::regclass AND objid = pg_type.oid);
SELECT 'constraint', contype, count(*) FROM pg_constraint JOIN s ON s.oid = connamespace WHERE contype IN ('c', 'f', 'p', 'u', 'x', 't') GROUP BY contype ORDER BY contype;
SELECT 'indexes', count(*) FROM pg_index JOIN pg_class c ON c.oid = indexrelid JOIN s ON s.oid = relnamespace WHERE indisvalid;
SQL
  done <<<"$dbs"
}
