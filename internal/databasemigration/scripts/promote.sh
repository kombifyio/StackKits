say() { printf 'stackkit-db: %s\n' "$*"; }
# One digest over every file, link, mode and owner, the root included.
tree() {
  cd "$1"
  {
    find . -type f -exec sha256sum {} + | LC_ALL=C sort -k 2
    find . -exec stat -c '%F|%a|%u:%g|%n' {} + | LC_ALL=C sort
    find . -type l -exec sh -c 'for l do printf "%s -> %s\n" "$l" "$(readlink "$l")"; done' sh {} + | LC_ALL=C sort
  } | sha256sum | cut -d ' ' -f 1
}
expected=$(tree /stackkit/old)
find /stackkit/new -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
cp -a /stackkit/old/. /stackkit/new/
sync
[ "$(tree /stackkit/new)" = "$expected" ] || { say "the database volume differs from the imported one"; exit 10; }
