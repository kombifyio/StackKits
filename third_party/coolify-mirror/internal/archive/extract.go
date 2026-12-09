package archive

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Extractor writes archive entries below Root, restoring numeric ownership,
// modes (incl. setuid/setgid/sticky), timestamps, xattrs, symlinks, hardlinks,
// device nodes and fifos. It never writes outside Root.
//
// kombify: every filesystem operation runs on directory descriptors opened
// beneath Root component by component with O_DIRECTORY|O_NOFOLLOW (the *at
// system calls), never on a path that the kernel resolves again. A symlink
// or non-directory in a parent component is refused, so a parent swapped
// while a merge restore writes into live data cannot redirect a write.
type Extractor struct {
	Root     string
	Progress func(int64)
	Warn     func(string)

	// VerbatimSymlinks restores symlink targets exactly as archived, also
	// absolute ones and ones that leave Root (kombify). Only Docker volume
	// extractors set it: such a target resolves inside the container that
	// mounts the volume. Host path extractors leave it false and skip such a
	// symlink, because host tools (compose, the proxy) follow host links.
	VerbatimSymlinks bool

	root    *os.Root
	rootDir *os.File
	dirs    []dirMeta
	dirRels map[string]bool
	buf     []byte
}

type dirMeta struct {
	path string
	rel  string // clean path relative to Root ("" for Root itself)
	hdr  tar.Header
}

const openDirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// NewExtractor prepares extraction into root (created if missing). The root
// itself must be a real directory, not a symlink (kombify). The path is
// cleaned first, so a trailing slash cannot make Lstat follow a symlinked
// root ("link/" names the directory it points to).
func NewExtractor(root string) (*Extractor, error) {
	root = filepath.Clean(root)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("restore root %s is a symlink", root)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("restore root %s is not a directory", root)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	dir, err := r.OpenFile(".", os.O_RDONLY, 0)
	if err != nil {
		r.Close()
		return nil, err
	}
	// os.OpenRoot follows a symlink: make sure it opened what Lstat saw.
	if dfi, err := dir.Stat(); err != nil || !os.SameFile(fi, dfi) {
		dir.Close()
		r.Close()
		return nil, fmt.Errorf("restore root %s changed while it was opened", root)
	}
	return &Extractor{Root: root, root: r, rootDir: dir, dirRels: map[string]bool{}, buf: make([]byte, 1<<20)}, nil
}

func (x *Extractor) warn(format string, a ...any) {
	if x.Warn != nil {
		x.Warn(fmt.Sprintf(format, a...))
	}
}

// cleanRel returns the clean Root-relative form of an archive path ("" for
// Root itself) and refuses any ".." component.
func cleanRel(rel string) (string, error) {
	rel = strings.TrimPrefix(rel, "/")
	for _, part := range strings.Split(rel, "/") {
		if part == ".." {
			return "", fmt.Errorf("unsafe path %q in backup", rel)
		}
	}
	return strings.TrimPrefix(path.Clean("/"+rel), "/"), nil
}

// safeJoin maps an archive-relative path to a path below Root (kombify).
// Every parent component below Root that already exists must be a real
// directory. This check is defence in depth and gives a clear message; the
// descriptor walk in openDir enforces the same rule without a race.
func (x *Extractor) safeJoin(rel string) (string, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return "", err
	}
	if clean == "" {
		return x.Root, nil
	}
	parts := strings.Split(clean, "/")
	cur := ""
	for _, part := range parts[:len(parts)-1] {
		cur = path.Join(cur, part)
		fi, err := x.root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			break // the rest is created as real directories by openDir
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("path %q goes through a symlink", rel)
		}
		if !fi.IsDir() {
			return "", fmt.Errorf("path %q goes through a non-directory", rel)
		}
	}
	return filepath.Join(x.Root, filepath.FromSlash(clean)), nil
}

// openDir opens the directory rel (clean, "" for Root) component by component
// from Root with O_DIRECTORY|O_NOFOLLOW, so no symlink is ever followed. With
// create, missing components are made as directories and every component is
// recorded as a directory of this extraction (no later entry replaces it).
// The caller closes the returned descriptor.
func (x *Extractor) openDir(rel string, create bool) (int, error) {
	if x.root == nil {
		return -1, errors.New("extractor is closed")
	}
	fd, err := unix.Openat(int(x.rootDir.Fd()), ".", openDirFlags, 0)
	runtime.KeepAlive(x.rootDir) // the raw descriptor stays valid during the call
	if err != nil {
		return -1, err
	}
	if rel == "" {
		return fd, nil
	}
	cur := ""
	for _, part := range strings.Split(rel, "/") {
		cur = path.Join(cur, part)
		next, err := unix.Openat(fd, part, openDirFlags, 0)
		if errors.Is(err, unix.ENOENT) && create {
			if merr := unix.Mkdirat(fd, part, 0o755); merr != nil && !errors.Is(merr, unix.EEXIST) {
				unix.Close(fd)
				return -1, fmt.Errorf("mkdir %s: %w", cur, merr)
			}
			next, err = unix.Openat(fd, part, openDirFlags, 0)
		}
		unix.Close(fd)
		if err != nil {
			if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
				return -1, fmt.Errorf("path %q is a symlink or not a directory", cur)
			}
			return -1, fmt.Errorf("open %s: %w", cur, err)
		}
		if create {
			x.dirRels[cur] = true
		}
		fd = next
	}
	return fd, nil
}

// openParent returns a descriptor of the parent directory of clean (creating
// missing parents) and the final component name.
func (x *Extractor) openParent(clean string, create bool) (int, string, error) {
	dir := path.Dir(clean)
	if dir == "." {
		dir = ""
	}
	fd, err := x.openDir(dir, create)
	return fd, path.Base(clean), err
}

// Entry extracts one entry. rel is the path relative to the extraction root;
// for hardlinks, linkRel is the relative path of the link target.
func (x *Extractor) Entry(rel string, hdr *tar.Header, r io.Reader, linkRel string) error {
	if x.root == nil {
		return errors.New("extractor is closed")
	}
	target, err := x.safeJoin(rel)
	if err != nil {
		return err
	}
	clean, _ := cleanRel(rel) // already validated by safeJoin
	if hdr.Typeflag != tar.TypeDir && isReplacingType(hdr.Typeflag) {
		// kombify: Root and every directory recorded by this extraction
		// (explicit entries and the parents of every entry) stay directories.
		if clean == "" {
			return fmt.Errorf("entry %q would replace the restore root", rel)
		}
		if x.dirRels[clean] {
			return fmt.Errorf("entry %q would replace a directory restored earlier", rel)
		}
	}
	if hdr.Typeflag == tar.TypeSymlink && !x.VerbatimSymlinks && symlinkEscapes(clean, hdr.Linkname) {
		x.warn("skipped symlink %s -> %s: its target leaves %s", target, hdr.Linkname, x.Root)
		return nil
	}

	if clean == "" {
		if hdr.Typeflag == tar.TypeDir {
			x.dirs = append(x.dirs, dirMeta{path: target, rel: "", hdr: *hdr})
		}
		return nil
	}
	if !isReplacingType(hdr.Typeflag) {
		if hdr.Typeflag != tar.TypeXGlobalHeader && hdr.Typeflag != tar.TypeXHeader {
			x.warn("skipped unsupported entry %s (type %c)", rel, hdr.Typeflag)
		}
		return nil
	}

	pfd, base, err := x.openParent(clean, true)
	if err != nil {
		return fmt.Errorf("restore %s: %w", target, err)
	}
	defer unix.Close(pfd)
	var st unix.Stat_t
	exists := unix.Fstatat(pfd, base, &st, unix.AT_SYMLINK_NOFOLLOW) == nil
	kind := st.Mode & unix.S_IFMT

	switch hdr.Typeflag {
	case tar.TypeDir:
		if exists && kind != unix.S_IFDIR {
			if err := removeAt(pfd, base); err != nil {
				return fmt.Errorf("replace %s: %w", target, err)
			}
			exists = false
		}
		if !exists {
			if err := unix.Mkdirat(pfd, base, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
				return fmt.Errorf("mkdir %s: %w", target, err)
			}
		}
		x.dirs = append(x.dirs, dirMeta{path: target, rel: clean, hdr: *hdr})
		x.dirRels[clean] = true
		return nil

	case tar.TypeReg, tar.TypeRegA:
		// Anything but a plain, singly linked file is removed first, so the
		// write reaches no other inode (kombify).
		if exists && (kind != unix.S_IFREG || st.Nlink > 1) {
			if err := removeAt(pfd, base); err != nil {
				return fmt.Errorf("replace %s: %w", target, err)
			}
		}
		fd, err := unix.Openat(pfd, base, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err != nil {
			return fmt.Errorf("create %s: %w", target, err)
		}
		f := os.NewFile(uintptr(fd), target)
		_, err = io.CopyBuffer(f, &progressReader{r: r, fn: x.Progress}, x.buf)
		if err == nil {
			err = x.applyFd(f, hdr)
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("write %s: %w", target, err)
		}
		x.setTimesAt(pfd, base, target, hdr)
		return nil

	case tar.TypeSymlink:
		// Never followed by the extractor; host extractors only restore
		// targets that stay below Root (symlinkEscapes above).
		if exists && kind == unix.S_IFDIR {
			// kombify: never swap an existing directory for a symlink.
			return fmt.Errorf("symlink %q would replace an existing directory", rel)
		}
		if err := removeAt(pfd, base); err != nil {
			return fmt.Errorf("replace %s: %w", target, err)
		}
		if err := unix.Symlinkat(hdr.Linkname, pfd, base); err != nil {
			return fmt.Errorf("symlink %s: %w", target, err)
		}
		if err := unix.Fchownat(pfd, base, hdr.Uid, hdr.Gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			x.warn("chown %s: %v", target, err)
		}
		x.setTimesAt(pfd, base, target, hdr)
		return nil

	case tar.TypeLink:
		srcClean, err := cleanRel(linkRel)
		if err != nil {
			return err
		}
		if srcClean == "" || srcClean == clean {
			return fmt.Errorf("hardlink %q has an invalid target %q", rel, linkRel)
		}
		if _, err := x.safeJoin(linkRel); err != nil {
			return err
		}
		spfd, sbase, err := x.openParent(srcClean, false)
		if err != nil {
			return fmt.Errorf("hardlink %s: %w", target, err)
		}
		defer unix.Close(spfd)
		// kombify: linkat links a symlink inode itself, so a hardlink to a
		// symlink would place that link at another depth, where a target that
		// was checked by symlinkEscapes at its own depth can leave Root. Host
		// path extractors refuse it; the archive writer (tree.go) only emits
		// hardlinks for regular files.
		var sst unix.Stat_t
		if err := unix.Fstatat(spfd, sbase, &sst, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("hardlink %s: %w", target, err)
		}
		if !x.VerbatimSymlinks && sst.Mode&unix.S_IFMT == unix.S_IFLNK {
			return fmt.Errorf("hardlink %q points at the symlink %q", rel, linkRel)
		}
		if err := removeAt(pfd, base); err != nil {
			return fmt.Errorf("replace %s: %w", target, err)
		}
		// linkat without AT_SYMLINK_FOLLOW links a symlink itself, never its target.
		if err := unix.Linkat(spfd, sbase, pfd, base, 0); err != nil {
			return fmt.Errorf("hardlink %s: %w", target, err)
		}
		return nil

	case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
		if err := removeAt(pfd, base); err != nil {
			return fmt.Errorf("replace %s: %w", target, err)
		}
		mode := uint32(hdr.Mode & 0o7777)
		want := uint32(unix.S_IFIFO)
		switch hdr.Typeflag {
		case tar.TypeChar:
			want = unix.S_IFCHR
		case tar.TypeBlock:
			want = unix.S_IFBLK
		}
		// The archive is input: a device number outside uint32 is refused rather
		// than truncated into a different device.
		if hdr.Devmajor < 0 || hdr.Devmajor > math.MaxUint32 || hdr.Devminor < 0 || hdr.Devminor > math.MaxUint32 {
			x.warn("mknod %s: device %d:%d out of range", target, hdr.Devmajor, hdr.Devminor)
			return nil
		}
		dev := unix.Mkdev(uint32(hdr.Devmajor), uint32(hdr.Devminor))        // #nosec G115 -- both numbers are checked to lie in 0..math.MaxUint32 just above
		if err := unix.Mknodat(pfd, base, mode|want, int(dev)); err != nil { // #nosec G115 -- unix.Mknodat takes the device number as int and hands the same 64 bits to the kernel, so a value above math.MaxInt carries the identical bit pattern
			x.warn("mknod %s: %v", target, err)
			return nil
		}
		_ = unix.Fchownat(pfd, base, hdr.Uid, hdr.Gid, unix.AT_SYMLINK_NOFOLLOW)
		if err := chmodNoFollow(pfd, base, want, uint32(hdr.Mode&0o777)); err != nil {
			x.warn("chmod %s: %v", target, err)
		}
		x.setTimesAt(pfd, base, target, hdr)
		return nil
	}
	return nil
}

// symlinkEscapes reports whether a symlink at clean (Root-relative) with this
// target can resolve outside Root (kombify). Absolute targets escape. A
// relative target may climb with leading ".." up to the link's own depth
// (its parents are real directories below Root), but no ".." may follow a
// name, because that name may itself be a symlink the kernel resolves first.
func symlinkEscapes(clean, linkname string) bool {
	if linkname == "" || path.IsAbs(linkname) {
		return true
	}
	depth := strings.Count(clean, "/") // directories between Root and the link
	named := false
	for _, part := range strings.Split(linkname, "/") {
		switch part {
		case "", ".":
		case "..":
			if named {
				return true
			}
			depth--
			if depth < 0 {
				return true
			}
		default:
			named = true
		}
	}
	return false
}

// removeAt removes name below the directory dirfd without following a
// symlink anywhere; a missing name is not an error.
func removeAt(dirfd int, name string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		if err := unix.Unlinkat(dirfd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
		return nil
	}
	fd, err := unix.Openat(dirfd, name, openDirFlags, 0)
	if err != nil {
		return err
	}
	d := os.NewFile(uintptr(fd), name)
	names, err := d.Readdirnames(-1)
	if err == nil {
		for _, n := range names {
			if err = removeAt(fd, n); err != nil {
				break
			}
		}
	}
	d.Close()
	if err != nil {
		return err
	}
	if err := unix.Unlinkat(dirfd, name, unix.AT_REMOVEDIR); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

// chmodNoFollow changes the mode of name below dirfd, which must still be of
// type want (a device node or fifo just created), without following a symlink.
func chmodNoFollow(dirfd int, name string, want, mode uint32) error {
	err := unix.Fchmodat(dirfd, name, mode, unix.AT_SYMLINK_NOFOLLOW) // fchmodat2, Linux 6.6+
	if err == nil {
		return nil
	}
	if !errors.Is(err, unix.EOPNOTSUPP) && !errors.Is(err, unix.ENOSYS) {
		return err
	}
	return chmodViaPath(dirfd, name, want, mode)
}

// chmodViaPath is the chmodNoFollow fallback for kernels without fchmodat2:
// it pins the inode with O_PATH|O_NOFOLLOW, checks its type and changes it
// through its /proc descriptor link, which names exactly that inode.
func chmodViaPath(dirfd int, name string, want, mode uint32) error {
	fd, err := unix.Openat(dirfd, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != want {
		return fmt.Errorf("%s changed type during restore", name)
	}
	return unix.Fchmodat(unix.AT_FDCWD, "/proc/self/fd/"+strconv.Itoa(fd), mode, 0)
}

// isReplacingType reports whether an entry of this type writes a filesystem
// object at its path (headers and unsupported types write nothing).
func isReplacingType(t byte) bool {
	switch t {
	case tar.TypeDir, tar.TypeReg, tar.TypeRegA, tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
		return true
	}
	return false
}

func (x *Extractor) applyFd(f *os.File, hdr *tar.Header) error {
	if err := f.Chown(hdr.Uid, hdr.Gid); err != nil {
		x.warn("chown %s: %v", f.Name(), err)
	}
	// chmod after chown: chown clears setuid/setgid bits.
	defer runtime.KeepAlive(f) // raw descriptors below stay valid during each call
	if err := unix.Fchmod(int(f.Fd()), fileMode(hdr)); err != nil {
		return err
	}
	for k, v := range hdr.PAXRecords {
		if name, ok := strings.CutPrefix(k, "SCHILY.xattr."); ok && keepXattr(name) {
			if err := unix.Fsetxattr(int(f.Fd()), name, []byte(v), 0); err != nil {
				xattrFailed(name, f.Name(), err)
			}
		}
	}
	return nil
}

// keepXattr skips SELinux labels (host specific; Docker relabels volumes itself).
func keepXattr(name string) bool {
	return name != "security.selinux"
}

// xattrFailed only logs: filesystems without xattr support are common and
// the data itself is restored correctly.
func xattrFailed(name, path string, err error) {
	if xattrLog != nil {
		xattrLog(fmt.Sprintf("xattr %s on %s: %v", name, path, err))
	}
}

// xattrLog receives non-critical extended attribute errors (debug log).
var xattrLog func(string)

// SetDebugLog routes non-critical extraction messages to a debug log.
func SetDebugLog(f func(string)) { xattrLog = f }

func fileMode(hdr *tar.Header) uint32 {
	m := uint32(hdr.Mode & 0o777)
	if hdr.Mode&0o4000 != 0 {
		m |= unix.S_ISUID
	}
	if hdr.Mode&0o2000 != 0 {
		m |= unix.S_ISGID
	}
	if hdr.Mode&0o1000 != 0 {
		m |= unix.S_ISVTX
	}
	return m
}

func timespecs(hdr *tar.Header) []unix.Timespec {
	mt := hdr.ModTime
	if mt.IsZero() {
		mt = time.Now()
	}
	return []unix.Timespec{unix.NsecToTimespec(mt.UnixNano()), unix.NsecToTimespec(mt.UnixNano())}
}

// setTimesAt sets the times of name below dirfd itself (never a symlink target).
func (x *Extractor) setTimesAt(dirfd int, name, display string, hdr *tar.Header) {
	if err := unix.UtimesNanoAt(dirfd, name, timespecs(hdr), unix.AT_SYMLINK_NOFOLLOW); err != nil {
		x.warn("times %s: %v", display, err)
	}
}

// Finish applies directory ownership, modes, xattrs and times (deepest first,
// so writing children does not change a parent's mtime afterwards), then
// closes the Extractor.
//
// kombify: each directory is opened beneath Root component by component with
// O_DIRECTORY|O_NOFOLLOW and changed through its descriptor, so a recorded
// path that is no longer a real directory below Root (for example replaced
// by a symlink) is skipped instead of changing a file elsewhere on the host.
func (x *Extractor) Finish() error {
	defer x.Close()
	if x.root == nil {
		return nil
	}
	// kombify: depth comes from the clean Root-relative path, so the form of
	// Root (a trailing slash) cannot reorder Root among its children.
	sort.SliceStable(x.dirs, func(i, j int) bool { return relDepth(x.dirs[i].rel) > relDepth(x.dirs[j].rel) })
	for _, d := range x.dirs {
		x.finishDir(d)
	}
	return nil
}

// relDepth is the number of components of a clean Root-relative path (0 for Root).
func relDepth(rel string) int {
	if rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

// Close releases the restore root without applying directory metadata
// (Finish does both). It is safe to call more than once.
func (x *Extractor) Close() error {
	x.dirs, x.dirRels = nil, map[string]bool{}
	if x.root == nil {
		return nil
	}
	x.rootDir.Close()
	err := x.root.Close()
	x.root, x.rootDir = nil, nil
	return err
}

func (x *Extractor) finishDir(d dirMeta) {
	fd, err := x.openDir(d.rel, false)
	if err != nil {
		x.warn("skip metadata of %s: %v", d.path, err)
		return
	}
	defer unix.Close(fd)
	if err := unix.Fchown(fd, d.hdr.Uid, d.hdr.Gid); err != nil {
		x.warn("chown %s: %v", d.path, err)
	}
	if err := unix.Fchmod(fd, fileMode(&d.hdr)); err != nil {
		x.warn("chmod %s: %v", d.path, err)
	}
	for k, v := range d.hdr.PAXRecords {
		if name, ok := strings.CutPrefix(k, "SCHILY.xattr."); ok && keepXattr(name) {
			if err := unix.Fsetxattr(fd, name, []byte(v), 0); err != nil {
				xattrFailed(name, d.path, err)
			}
		}
	}
	// "." relative to the directory's own descriptor is that directory.
	if err := unix.UtimesNanoAt(fd, ".", timespecs(&d.hdr), 0); err != nil {
		x.warn("times %s: %v", d.path, err)
	}
}
