package backupexec

import "slices"

// Kopia 0.18 writes a repository file under a temporary name and renames it, but
// never flushes it to the disk. After a power cut the files of the last seconds
// can be empty, cut short or gone. One empty index file makes the whole
// repository unreadable, older backups included. A lost data file is worse than
// that: Kopia still counts its content as stored, so later backups of the same
// files would look good and miss it.
//
// Three rules keep a local backup safe from that. Everything a command wrote is
// on the disk before the command reports success, so a signed snapshot never
// names a file that a power cut can still take. The first read of the repository
// after each start of the server checks it once and takes out what got lost. And
// the next copy of every source after such a loss reads every file again.
//
// A command that can write holds a shared lock on the repository directory for as
// long as its Kopia process lives. The check takes the exclusive lock: it never
// runs beside a copy, whose newest files are not listed yet, nor beside a second
// check.

const runAndFlush = `exec 9<` + DefaultRepositoryPath + `; flock -s 9; "$@"; exec sync -f ` + DefaultRepositoryPath

// Kopia takes a file whose size and time did not change over from the snapshot
// before, without asking whether its content is still there. After a loss
// readAgain names the loss, and each source keeps the last loss it was read
// again for. Kopia ignores both files: the names of its own end in ".f".
const readAgain = DefaultRepositoryPath + `/.read-again`

// createSnapshot runs "kopia --config-file <file> snapshot create <source> …".
const createSnapshot = `exec 9<` + DefaultRepositoryPath + `; flock -s 9
loss=$(cat ` + readAgain + ` 2>/dev/null) || loss=
source=` + readAgain + `-$(printf '%s' "$6" | sha256sum | cut -c1-32)
if test "$loss" != "$(cat "$source" 2>/dev/null)"; then set -- "$@" --force-hash=100; fi
"$@"
test -z "$loss" || printf '%s\n' "$loss" > "$source"
exec sync -f ` + DefaultRepositoryPath

// The check removes empty files only: a file that Kopia finished is never empty.
// Then Kopia itself names every listed content whose data file is missing or too
// short, and exactly these contents are marked as deleted. The next copy stores
// them again, which also completes an older snapshot of an unchanged file.
// Everything else stays as it is, and a snapshot that still misses something is
// refused by the verification that every restore starts with.
//
// The files that name and encrypt the repository are written once and never
// touched. The cache of the off-site store lies inside the local one and belongs
// to another repository. Nothing the check prints may reach the output of the
// command after it. What the check cannot repair stays unmarked, and the command
// itself reports it.
const checkAfterStart = `
repository=` + DefaultRepositoryPath + ` config=` + DefaultConfigFile + ` cache=` + DefaultCacheDirectory + `
checked=$cache/.checked-since-start
start=$(cat /proc/sys/kernel/random/boot_id)
unchecked() { test "$(cat $checked 2>/dev/null)" != "$start"; }
empty() { find $repository -type f -name '*.f' -size 0 ! -name kopia.repository.f ! -name kopia.blobcfg.f ! -name kopia.storageconfig.f "$@"; }
verify() { kopia --config-file $config content verify 2>&1; }
lost() { date +%s.%N > ` + readAgain + ` && sync -f $repository; }
check() {
  if test -n "$(empty -print -quit)"; then
    lost && empty -delete && sync -f $repository || return
    find $cache -mindepth 2 -type f ! -path "$cache/offsite/*" -delete
  fi
  if ! report=$(verify); then
    contents=$(printf '%s\n' "$report" | sed -n 's/.*error content \([0-9a-z]*\) \(out of bounds of\|depends on missing\) .*/\1/p')
    test -n "$contents" && lost || return
    printf '%s\n' "$contents" | xargs -n 500 kopia --config-file $config --advanced-commands=enabled content delete || return
    sync -f $repository && verify || return
  fi
  printf '%s\n' "$start" > $checked
}
if unchecked && test -f $repository/kopia.repository.f && test -f $config; then
  ( flock -w 60 9 && unchecked && check ) 9<$repository >/dev/null 2>&1 </dev/null || true
fi
exec "$@"`

// localRepositoryScript runs one Kopia command, given as $@, on the local
// repository. Every operation starts with one of the two reads that check it.
func localRepositoryScript(command []string) string {
	if len(command) < 5 {
		return runAndFlush
	}
	switch name := command[3:5]; {
	case slices.Equal(name, []string{"repository", "status"}), slices.Equal(name, []string{"policy", "show"}):
		return checkAfterStart
	case slices.Equal(name, []string{"snapshot", "create"}):
		return createSnapshot
	}
	return runAndFlush
}
