[ -e "$work/exported" ] || stop "the export is incomplete"
PGUSER=$(cat "$work/superuser")
export PGUSER
IFS='|' read -r encoding collate ctype provider locale <"$work/locale"
options=(--encoding="$encoding" --lc-collate="$collate" --lc-ctype="$ctype")
case $provider in
  c) ;;
  i) options+=(--locale-provider=icu --icu-locale="$locale") ;;
  b) options+=(--locale-provider=builtin --builtin-locale="$locale") ;;
  *) stop "the database uses an unknown locale provider" ;;
esac
gosu postgres initdb -D "$work/new" --username="$PGUSER" --auth=trust "${options[@]}"
[ "$(cat "$work/new/PG_VERSION")" = "$NEW_MAJOR" ] || stop "the new image is not PostgreSQL $NEW_MAJOR"
gosu postgres cp "$work"/conf/* "$work/new/"
private_server "$work/new"
say "importing into PostgreSQL $NEW_MAJOR"
# initdb already created the first superuser; the dump sets its password and
# attributes.
line=$(LC_ALL=C grep -nxF -m 1 "CREATE ROLE \"${PGUSER//\"/\"\"}\";" "$work/dump.sql")
LC_ALL=C sed "${line%%:*}d" "$work/dump.sql" | psql -o /dev/null
vacuumdb --all --analyze-only --quiet
say "comparing every table with PostgreSQL $OLD_MAJOR"
contents >"$work/contents.new"
same_contents
server "$work/new" -m fast stop
# Once more with its own settings: it must open before it becomes the database.
server "$work/new" -o "$private" start
server "$work/new" -m fast stop
result
target=$(data_directory "$new" "$NEW_MAJOR")
if [ "$target" = "$new" ]; then
  shopt -s dotglob
  mv "$work"/new/* "$new"/
  chmod 700 "$new"
else
  mkdir -p "${target%/*}"
  chown postgres: "${target%/*}"
  mv "$work/new" "$target"
fi
chown postgres: "$new"
sync
rm -rf "$work"
sync
say "PostgreSQL $NEW_MAJOR is ready"
