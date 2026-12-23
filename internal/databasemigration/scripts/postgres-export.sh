data=$(data_directory "$old" "$OLD_MAJOR")
[ -s "$data/PG_VERSION" ] || stop "the volume holds no PostgreSQL $OLD_MAJOR data"
[ "$(cat "$data/PG_VERSION")" = "$OLD_MAJOR" ] || stop "the volume holds PostgreSQL $(head -c 8 "$data/PG_VERSION" | tr -cd 0-9.), not $OLD_MAJOR"
[ -z "$(ls -A "$data/pg_tblspc")" ] && [ ! -L "$data/pg_wal" ] || stop "the database keeps files outside its volume"
require_space "$data"
state=$(sha256sum <"$data/global/pg_control")
say "copying the PostgreSQL $OLD_MAJOR data"
rm -rf "$work"
mkdir "$work"
cp -a "$data" "$work/old"
[ "$(sha256sum <"$data/global/pg_control")" = "$state" ] || stop "PostgreSQL wrote to its data during the copy"
# The caller proved that nothing runs on the volume: a lock file is the rest
# of a crash, and the copy recovers from it.
rm -f "$work/old/postmaster.pid"
echo "local all all trust" >"$work/trust.conf"
chown -R postgres: "$work"
# The bootstrap superuser always has OID 10; single-user mode answers without
# knowing its name.
echo 'SELECT rolname FROM pg_roles WHERE oid = 10' | gosu postgres postgres --single -D "$work/old" -c archive_mode=off postgres |
  sed -n 's/^.*1: rolname = "\(.*\)"\t(typeid.*$/\1/p' >"$work/superuser"
PGUSER=$(cat "$work/superuser")
export PGUSER
[ -n "$PGUSER" ] || stop "the database names no superuser"
private_server "$work/old"
[ "$(psql -c "SELECT count(*) FROM pg_database WHERE datname <> 'template0' AND (NOT datallowconn OR datconnlimit = -2)")" = 0 ] || stop "a database accepts no connection and cannot be exported"
[ "$(psql -c "SELECT count(*) FROM pg_prepared_xacts")" = 0 ] || stop "a prepared transaction is still open"
psql -c "SELECT pg_encoding_to_char(encoding), datcollate, datctype, coalesce(to_jsonb(d) ->> 'datlocprovider', 'c'), coalesce(to_jsonb(d) ->> 'datlocale', to_jsonb(d) ->> 'daticulocale', '') FROM pg_database d WHERE datname = 'template0'" >"$work/locale"
say "exporting every database"
contents >"$work/contents.old"
pg_dumpall --quote-all-identifiers --file="$work/dump.sql"
server "$work/old" -m fast stop
mkdir "$work/conf"
cp "$work/old/pg_hba.conf" "$work/old/pg_ident.conf" "$work/old/postgresql.auto.conf" "$work/conf/"
[ "$(sha256sum <"$data/global/pg_control")" = "$state" ] || stop "PostgreSQL wrote to its data during the export"
rm -rf "$work/old"
chown -R postgres: "$work"
sync
touch "$work/exported"
say "export complete"
