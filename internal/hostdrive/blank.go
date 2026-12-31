package hostdrive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrNotBlank reports a disk that holds something, or that could not be read
// in full, so that nothing proves it empty. It is never formatted.
var ErrNotBlank = errors.New("the disk is not proven empty, so it is not formatted")

// ScanProgress is how far the read of a disk has come.
type ScanProgress struct {
	DoneBytes  int64 `json:"doneBytes"`
	TotalBytes int64 `json:"totalBytes"`
	// BytesPerSecond is measured on this disk since the read began.
	BytesPerSecond float64       `json:"bytesPerSecond"`
	Elapsed        time.Duration `json:"elapsed"`
	// Remaining follows from the measured speed; zero until it is known.
	Remaining time.Duration `json:"remaining"`
}

// PrepareOptions are what the owner chose for a blank disk.
type PrepareOptions struct {
	// ForMedia labels the new filesystem for media instead of the backup.
	ForMedia bool
	// Protected names the paths whose disk is never touched, as for Detect.
	Protected []string
	// Progress is called about once a second while the disk is read.
	Progress func(ScanProgress)
}

const (
	scanChunk = 4 << 20
	// The start and the end, where partition tables, filesystems and their
	// copies lie, are read a second time before the disk is released.
	recheckHead = 64 << 20
	recheckTail = 64 << 20
)

// readZeros reads every byte from offset to end and fails on the first that
// is not zero, on any read error and as soon as ctx ends. Nothing is written.
func readZeros(ctx context.Context, disk io.ReaderAt, offset, end, total int64, progress func(ScanProgress)) error {
	buffer, zero := make([]byte, scanChunk), make([]byte, scanChunk)
	started, reported, first := time.Now(), time.Now(), offset
	report := func(done int64) {
		if progress == nil {
			return
		}
		state := ScanProgress{DoneBytes: done, TotalBytes: total, Elapsed: time.Since(started)}
		if seconds := state.Elapsed.Seconds(); seconds > 0 && done > first {
			state.BytesPerSecond = float64(done-first) / seconds
			state.Remaining = time.Duration(float64(end-done) / state.BytesPerSecond * float64(time.Second))
		}
		progress(state)
	}
	for offset < end {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("the check was stopped at %s of %s and nothing was written: %w", FormatBytes(offset), FormatBytes(total), err)
		}
		part := buffer[:min(int64(scanChunk), end-offset)]
		if read, err := disk.ReadAt(part, offset); err != nil || read != len(part) {
			return fmt.Errorf("%w: it could not be read at %s: %w", ErrNotBlank, FormatBytes(offset), errors.Join(err, io.ErrUnexpectedEOF))
		}
		if !bytes.Equal(part, zero[:len(part)]) {
			return fmt.Errorf("%w: it holds data at %s", ErrNotBlank, FormatBytes(offset))
		}
		offset += int64(len(part))
		if time.Since(reported) >= time.Second || offset == end {
			reported = time.Now()
			report(offset)
		}
	}
	return nil
}

// verifyBlank reads all addressable bytes of an open disk and, on the same
// handle, its size and both ends once more.
func verifyBlank(ctx context.Context, disk *os.File, size int64, progress func(ScanProgress)) error {
	measure := func() error {
		if end, err := disk.Seek(0, io.SeekEnd); err != nil || end != size || size <= 0 {
			return fmt.Errorf("%w: its size changed", ErrNotBlank)
		}
		return nil
	}
	if err := measure(); err != nil {
		return err
	}
	if err := readZeros(ctx, disk, 0, size, size, progress); err != nil {
		return err
	}
	if err := measure(); err != nil {
		return err
	}
	if err := readZeros(ctx, disk, 0, min(size, recheckHead), size, nil); err != nil {
		return err
	}
	return readZeros(ctx, disk, max(0, size-recheckTail), size, size, nil)
}

// inUse reports what holds the disk: a volume group, RAID, encrypted mapping
// or partition the listing did not show.
func inUse(device string) error {
	resolved, err := filepath.EvalSymlinks(device)
	if err != nil {
		return err
	}
	folder := path.Join("/sys/class/block", filepath.Base(resolved))
	if holders, err := os.ReadDir(path.Join(folder, "holders")); err != nil || len(holders) != 0 {
		return errors.New("it is in use by something else on this server")
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := os.Stat(path.Join(folder, entry.Name(), "partition")); err == nil {
			return errors.New("it is split into parts")
		}
	}
	if flag, err := os.ReadFile(path.Join(folder, "ro")); err != nil || strings.TrimSpace(string(flag)) != "0" { // #nosec G304 -- kernel attribute of a validated device.
		return errors.New("it is write-protected")
	}
	return nil
}

// preparing keeps one process from preparing two disks, or one disk twice.
var preparing sync.Mutex

// lockPrepare keeps other commands on this server out while a disk is
// checked and formatted. The lock of a command that was killed is taken over.
func lockPrepare() (release func(), err error) {
	preparing.Lock()
	fail := func(err error) (func(), error) {
		preparing.Unlock()
		return nil, err
	}
	if err := os.MkdirAll(privateMountRoot, 0o700); err != nil {
		return fail(err)
	}
	name := path.Join(privateMountRoot, "prepare.lock")
	for attempt := 0; ; attempt++ {
		lock, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- fixed name in a folder only root reaches.
		if err == nil {
			_, _ = lock.WriteString(strconv.Itoa(os.Getpid()))
			_ = lock.Close()
			return func() { _ = os.Remove(name); preparing.Unlock() }, nil
		}
		owner, _ := os.ReadFile(name) // #nosec G304 -- the same fixed name.
		process, parseErr := strconv.Atoi(strings.TrimSpace(string(owner)))
		_, running := os.Stat("/proc/" + strconv.Itoa(process))
		if !errors.Is(err, os.ErrExist) || attempt > 0 || parseErr != nil || process <= 0 || !errors.Is(running, os.ErrNotExist) {
			return fail(errors.New("another command is preparing a drive on this server; wait for it to finish"))
		}
		_ = os.Remove(name)
	}
}

// PrepareBlank puts one new filesystem on a disk that is proven empty and
// returns the drive as it is afterwards. The drives are looked at again at
// this moment and compared with what the owner confirmed. The disk is then
// opened for this command alone and every byte of it is read: any filesystem,
// partition table, signature, data, read error or interruption leaves it
// untouched. Cancelling ctx stops the read without anything being written.
func PrepareBlank(ctx context.Context, confirmed Confirmation, options PrepareOptions) (Drive, error) {
	release, err := lockPrepare()
	if err != nil {
		return Drive{}, err
	}
	defer release()
	drive, err := Reprobe(ctx, confirmed, options.Protected...)
	if err != nil {
		return Drive{}, err
	}
	if drive.State != StateBlank || drive.UUID != "" || drive.MountPoint != "" || !safeDevicePath.MatchString(drive.Path) || drive.Path != drive.Physical.Device {
		return Drive{}, fmt.Errorf("%s is not an empty drive, so it is not formatted", drive.Name)
	}
	// A device name is given to the next disk that is plugged in, so the kernel
	// is asked which disk this is before and after the checks.
	checked, err := identifyDisk(drive.Path)
	if err != nil || checked.size != drive.SizeBytes {
		return Drive{}, fmt.Errorf("%s changed since it was listed, so it is not formatted", drive.Name)
	}
	if err := inUse(drive.Path); err != nil {
		return Drive{}, fmt.Errorf("%s is not formatted: %w", drive.Name, err)
	}
	if err := probeEmpty(ctx, drive); err != nil {
		return Drive{}, err
	}
	// Exclusive: the kernel refuses while a mount, swap, RAID or volume group
	// has the disk, and refuses those while it is read here.
	disk, err := os.OpenFile(drive.Path, os.O_RDONLY|syscall.O_EXCL, 0) // #nosec G304 -- validated device path, read only.
	switch {
	case errors.Is(err, os.ErrPermission):
		return Drive{}, fmt.Errorf("%s %s", drive.Name, reasonUnchecked)
	case err != nil:
		return Drive{}, fmt.Errorf("%s is in use or cannot be opened, so it is not formatted: %w", drive.Name, err)
	}
	err = verifyBlank(ctx, disk, checked.size, options.Progress)
	// A second handle keeps this very disk open until the filesystem is on it:
	// the tool that writes it needs the disk for itself.
	held, holdErr := os.Open(drive.Path) // #nosec G304 -- the same validated device path.
	err = errors.Join(err, holdErr, disk.Close())
	if held != nil {
		defer func() { _ = held.Close() }()
	}
	if err != nil {
		return Drive{}, fmt.Errorf("%s: %w", drive.Name, err)
	}
	// From here on the steps are short; the read above has no time limit.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := probeEmpty(ctx, drive); err != nil {
		return Drive{}, err
	}
	if now, err := identifyDisk(drive.Path); err != nil || now != checked || inUse(drive.Path) != nil {
		return Drive{}, fmt.Errorf("%s was replaced while it was checked, so it is not formatted", drive.Name)
	}
	label := backupLabel
	if options.ForMedia {
		label = mediaLabel
	}
	if _, err := run(ctx, "mkfs.ext4", "-q", "-m", "0", "-L", label, drive.Path); err != nil {
		return Drive{}, fmt.Errorf("prepare %s: %w", drive.Name, err)
	}
	// The next step finds the drive through udev, which learns of the new
	// filesystem a moment later.
	_, _ = run(ctx, "udevadm", "settle", "--timeout=10")
	uuid, err := run(ctx, "blkid", "--probe", "-s", "UUID", "-o", "value", drive.Path)
	if err != nil || !safeUUID.MatchString(uuid) {
		return Drive{}, fmt.Errorf("%s was formatted but its identifier could not be read; unplug it, plug it in again and repeat", drive.Name)
	}
	drive.ID, drive.UUID, drive.FSType, drive.Label, drive.State, drive.Reason = uuid, uuid, "ext4", label, StateReady, ""
	drive.observe(time.Now().UTC().Truncate(time.Second))
	return drive, nil
}

// reportTo writes one line about the read to out every half minute.
func reportTo(out io.Writer, name string) func(ScanProgress) {
	var last time.Time
	return func(state ScanProgress) {
		if state.DoneBytes != state.TotalBytes && time.Since(last) < 30*time.Second {
			return
		}
		last = time.Now()
		line := fmt.Sprintf("Checking that %s is empty: %s of %s", name, FormatBytes(state.DoneBytes), FormatBytes(state.TotalBytes))
		if state.Remaining > 0 {
			line += fmt.Sprintf(", about %s left at %s per second", state.Remaining.Round(time.Minute), FormatBytes(int64(state.BytesPerSecond)))
		}
		_, _ = fmt.Fprintln(out, line+". Nothing is written until the whole drive was read; Ctrl+C stops it.")
	}
}
