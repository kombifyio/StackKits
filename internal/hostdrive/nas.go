package hostdrive

// A share of a NAS as a place for application data. StackKits does not mount
// one: the owner keeps it in /etc/fstab. What that entry says is reviewed, and
// what the share does is measured here, before an application is given a folder
// on it.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/storagequalify"
)

const (
	nasVolumePrefix = "nas-"
	// nasAnswerLimit bounds one question to a NAS that is mounted. A mount that
	// passed the outage check answers or fails well before.
	nasAnswerLimit = storagequalify.DefaultNASMaxOutageDetection + 10*time.Second
	// nasSilence is after how long a simulated outage ends by itself, should
	// this command be killed in the middle of it.
	nasSilence        = nasAnswerLimit + 30*time.Second
	nasLatencySamples = 5
)

// NASShare is a share this server keeps mounted.
type NASShare struct {
	storagequalify.NASMount
	// Source is what is mounted, as in fstab: //nas/share or nas:/export.
	Source string
	// AuthNote says why the login of the share could not be established.
	AuthNote string
	address  netip.Addr
	ports    string // the NAS serves the share from these, as iptables lists them
}

// IsNASVolume reports whether a binding leads to a share of a NAS.
func IsNASVolume(id string) bool { return strings.HasPrefix(id, nasVolumePrefix) }

func nasProtocol(fsType string) storagequalify.TargetType {
	switch fsType {
	case "nfs", "nfs4":
		return storagequalify.TargetNFS
	case "cifs", "smb3":
		return storagequalify.TargetSMB
	default:
		return ""
	}
}

// nasVolumeID is the identity of a share: the same share under the same name.
func nasVolumeID(fsType, source string) string {
	sum := sha256.Sum256([]byte(string(nasProtocol(fsType)) + "\x00" + nasSource(source)))
	return nasVolumePrefix + hex.EncodeToString(sum[:16])
}

func nasSource(source string) string {
	if trimmed := strings.TrimRight(source, "/"); !strings.HasSuffix(trimmed, ":") {
		return trimmed
	}
	return source // nas:/ is the root of the exports
}

// VolumeID names the share in a binding.
func (s NASShare) VolumeID() string {
	fsType := "nfs"
	if s.Protocol == storagequalify.TargetSMB {
		fsType = "cifs"
	}
	return nasVolumeID(fsType, s.Source)
}

// Volume describes the share as a destination.
func (s NASShare) Volume(q storagequalify.NASQualification) (Volume, error) {
	free, err := askNAS(s.MountPoint, freeBytes)
	if err != nil {
		return Volume{}, err
	}
	at, mounted := mountAt(s.MountPoint)
	return Volume{ID: s.VolumeID(), MountPoint: s.MountPoint, ReadOnly: at.readOnly, FreeBytes: free, Usable: mounted && q.Qualified(), Reason: q.Detail}, nil
}

// FindNAS reads what fstab and the kernel say about the share mounted at point.
func FindNAS(ctx context.Context, point string) (NASShare, error) {
	var share NASShare
	if !path.IsAbs(point) || path.Clean(point) != point || point == "/" {
		return share, fmt.Errorf("%q is not the folder a share is mounted at", point)
	}
	table, err := os.ReadFile(fstabPath)
	if err != nil {
		return share, fmt.Errorf("read the mounts this server keeps: %w", err)
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\134`, `\`)
	var entry []string
	for line := range strings.Lines(string(table)) {
		fields := strings.Fields(line)
		if len(fields) < 4 || strings.HasPrefix(fields[0], "#") || unescape.Replace(fields[1]) != point {
			continue
		}
		if entry != nil {
			return share, fmt.Errorf("%s has more than one entry in %s", point, fstabPath)
		}
		entry = fields
	}
	if entry == nil || nasProtocol(entry[2]) == "" {
		return share, fmt.Errorf("%s keeps no SMB or NFS share at %s; only a share this server mounts again after a restart can hold data", fstabPath, point)
	}
	share.Protocol, share.Source, share.MountPoint = nasProtocol(entry[2]), unescape.Replace(entry[0]), point
	share.Options = strings.Split(unescape.Replace(entry[3]), ",")
	share.Host, share.Export = splitNASSource(share.Protocol, share.Source)

	at, mounted := nasMountAt(point)
	if !mounted || nasVolumeID(at.fsType, at.source) != share.VolumeID() {
		return share, fmt.Errorf("the share %s is not mounted at %s; mount it first", share.Source, point)
	}
	// What was negotiated counts more than what was asked for.
	live := optionValues(strings.Split(at.super, ","))
	for _, name := range []string{"vers", "sec"} {
		if value := live[name]; value != "" {
			share.Options = append(share.Options, name+"="+value)
		}
	}
	options := optionValues(share.Options)
	if share.address, err = netip.ParseAddr(live["addr"]); err != nil {
		return share, fmt.Errorf("the address %s is reached at is not known", share.Host)
	}
	share.address = share.address.Unmap()
	share.Addresses = []netip.Addr{share.address}
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if resolved, err := net.DefaultResolver.LookupNetIP(lookup, "ip", share.Host); err == nil {
		share.Addresses = append(share.Addresses, resolved...)
	}
	// Linux tries the old port 139 when an SMB server does not answer on 445.
	share.ports = map[storagequalify.TargetType]string{storagequalify.TargetSMB: "445,139", storagequalify.TargetNFS: "2049"}[share.Protocol]
	for _, port := range []string{live["port"], options["port"]} {
		if number, err := strconv.ParseUint(port, 10, 16); err == nil && number != 0 {
			share.ports = port
		}
	}
	share.Auth, share.AuthNote = share.login(ctx, options)
	return share, nil
}

func splitNASSource(protocol storagequalify.TargetType, source string) (host, export string) {
	if protocol == storagequalify.TargetSMB {
		host, export, _ = strings.Cut(strings.TrimPrefix(strings.ReplaceAll(source, `\`, "/"), "//"), "/")
		return host, export
	}
	host, export, _ = strings.Cut(source, ":/")
	return strings.Trim(host, "[]"), "/" + export
}

func optionValues(options []string) map[string]string {
	values := map[string]string{}
	for _, option := range options {
		name, value, _ := strings.Cut(strings.TrimSpace(option), "=")
		values[strings.ToLower(name)] = value
	}
	return values
}

// nasMountAt returns the mount a process sees at point, the last one there.
func nasMountAt(point string) (mount, bool) {
	listed, err := mountedFilesystems()
	if err != nil {
		return mount{}, false
	}
	var at mount
	for _, candidate := range parseMountInfo(listed) {
		if candidate.point == point {
			at = candidate
		}
	}
	return at, nasProtocol(at.fsType) != ""
}

// login establishes how the NAS knows this server. For NFS only the NAS can
// say whom it gives the export to; an answer that names anyone else, a whole
// network included, makes the export an open one.
func (s *NASShare) login(ctx context.Context, options map[string]string) (storagequalify.NASAuth, string) {
	_, guest := options["guest"]
	if strings.HasPrefix(options["sec"], "krb5") {
		return storagequalify.NASAuthKerberos, ""
	}
	if s.Protocol == storagequalify.TargetSMB {
		if guest || options["sec"] == "none" {
			return storagequalify.NASAuthAnonymous, ""
		}
		file := options["credentials"]
		if file == "" {
			if file = options["cred"]; file != "" {
				s.Options = append(s.Options, "credentials="+file)
			}
		}
		if file == "" {
			return "", "the entry names no credentials file"
		}
		info, err := os.Stat(file)
		if err != nil {
			return "", "the credentials file cannot be read: " + err.Error()
		}
		if owner, _, err := migrationOwner(info); err != nil || owner != 0 || info.Mode().Perm()&0o077 != 0 {
			return "", "the credentials file " + file + " can be read by others than root; run chown root and chmod 600 on it"
		}
		return storagequalify.NASAuthCredentials, ""
	}
	ask, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ask, "showmount", "--no-headers", "--exports", s.address.String()).Output() // #nosec G204 -- a parsed address, no shell.
	if err != nil {
		return "", "the NAS does not tell whom it gives this export to (showmount -e): " + err.Error()
	}
	clients, found := exportClients(string(out), s.Export)
	if !found {
		return "", "the NAS does not list this export (showmount -e)"
	}
	for _, client := range clients {
		if !thisServer(ask, client) {
			return storagequalify.NASAuthAnonymous, "the export is also given to " + client
		}
	}
	return storagequalify.NASAuthHostAllowlist, ""
}

// exportClients reads the clients of the export that holds folder.
func exportClients(listing, folder string) (clients []string, found bool) {
	best := ""
	scanner := bufio.NewScanner(strings.NewReader(listing))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		within := fields[0] == "/" || folder == fields[0] || strings.HasPrefix(folder, strings.TrimSuffix(fields[0], "/")+"/")
		if within && len(fields[0]) >= len(best) {
			best, clients = fields[0], strings.FieldsFunc(strings.Join(fields[1:], ","), func(r rune) bool { return r == ',' })
		}
	}
	return clients, len(clients) != 0
}

// thisServer reports whether a client of an export is this server and nothing
// more. A network, a pattern and a name that cannot be resolved are not.
func thisServer(ctx context.Context, client string) bool {
	client = strings.TrimSuffix(strings.TrimSuffix(client, "/32"), "/128")
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", client)
	if err != nil || len(addresses) == 0 {
		return false
	}
	return !slices.ContainsFunc(addresses, func(a netip.Addr) bool { return !OwnAddress(a) })
}

// OwnAddress reports whether an address belongs to this server itself.
func OwnAddress(address netip.Addr) bool {
	if address = address.Unmap(); address.IsLoopback() {
		return true
	}
	own, err := net.InterfaceAddrs()
	return err == nil && slices.ContainsFunc(own, func(a net.Addr) bool {
		prefix, err := netip.ParsePrefix(a.String())
		return err == nil && prefix.Addr().Unmap() == address
	})
}

// askNAS runs one operation on a share and stops waiting for it in time. A
// mount set to wait for ever would keep this command as well.
func askNAS[T any](point string, ask func(string) (T, error)) (T, error) {
	type answer struct {
		value T
		err   error
	}
	answered := make(chan answer, 1)
	go func() {
		value, err := ask(point)
		answered <- answer{value, err}
	}()
	select {
	case got := <-answered:
		return got.value, got.err
	case <-time.After(nasAnswerLimit):
		var none T
		return none, fmt.Errorf("the NAS did not answer within %s", nasAnswerLimit)
	}
}

// Qualify reviews and measures the share. Applications must not use it yet: it
// is unmounted, mounted again and cut off from this server for a moment.
func (s NASShare) Qualify(ctx context.Context, need storagequalify.Access) storagequalify.NASQualification {
	return storagequalify.QualifyNAS(ctx, s.NASMount, need, storagequalify.NASPolicy{}, nasProbe{s})
}

// nasProbe measures the mounted share on this server.
type nasProbe struct{ share NASShare }

func (p nasProbe) Access(ctx context.Context, _ storagequalify.NASMount) (storagequalify.NASAccessResult, error) {
	return askNAS(p.share.MountPoint, func(point string) (result storagequalify.NASAccessResult, err error) {
		if err := listOne(point); err != nil {
			return result, err
		}
		result.Readable = true
		_, err = writeNASProbe(point)
		if err == nil {
			if uid, gid, checkAppUser := nasAppUserIDs(p.share.Options, point); checkAppUser {
				err = writeNASProbeAsUser(ctx, point, uid, gid)
			}
		}
		result.Writable = err == nil
		if errors.Is(err, syscall.EROFS) || errors.Is(err, os.ErrPermission) {
			err = nil
		}
		return result, err
	})
}

// nasAppUserIDs resolves a non-root application UID/GID configured on the NAS
// mount (explicit uid=/gid= mount options or non-root ownership of the mounted
// directory) so write qualification verifies access as that application user,
// not only as root.
func nasAppUserIDs(options []string, point string) (uid, gid uint32, ok bool) {
	values := optionValues(options)
	if rawUID, hasUID := values["uid"]; hasUID {
		parsedUID, err := strconv.ParseUint(rawUID, 10, 32)
		if err == nil && parsedUID > 0 {
			parsedGID := parsedUID
			if rawGID, hasGID := values["gid"]; hasGID {
				if g, gErr := strconv.ParseUint(rawGID, 10, 32); gErr == nil {
					parsedGID = g
				}
			}
			return uint32(parsedUID), uint32(parsedGID), true
		}
	}
	info, err := os.Stat(point)
	if err != nil {
		return 0, 0, false
	}
	ownerUID, ownerGID, err := migrationOwner(info)
	if err != nil || ownerUID <= 0 || ownerGID < 0 {
		return 0, 0, false
	}
	return uint32(ownerUID), uint32(ownerGID), true // #nosec G115 -- POSIX UID/GID verified non-negative above.
}

func listOne(folder string) error {
	open, err := os.Open(folder) // #nosec G304 -- the mount point the owner named.
	if err != nil {
		return err
	}
	defer func() { _ = open.Close() }()
	if _, err := open.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// writeNASProbe writes one small file, reads it back, removes it and returns
// the slowest of its steps.
func writeNASProbe(point string) (worst time.Duration, returnErr error) {
	name := filepath.Join(point, bindingProbePrefix+rand.Text())
	timed := func(step func() error) error {
		began := time.Now()
		err := step()
		worst = max(worst, time.Since(began))
		return err
	}
	content := []byte(rand.Text())
	var file *os.File
	if err := timed(func() (err error) {
		file, err = os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600) // #nosec G304 -- a random name on the share the owner named.
		return err
	}); err != nil {
		return worst, err
	}
	defer func() { returnErr = errors.Join(returnErr, timed(func() error { return os.Remove(name) })) }()
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	if err := timed(func() error {
		_, err := file.Write(content)
		return errors.Join(err, file.Sync())
	}); err != nil {
		return worst, err
	}
	read := make([]byte, len(content))
	if _, err := file.ReadAt(read, 0); err != nil {
		return worst, err
	}
	if string(read) != string(content) {
		return worst, errors.New("the share returned something else than was written")
	}
	return worst, nil
}

func (p nasProbe) Latency(ctx context.Context, _ storagequalify.NASMount) (storagequalify.NASLatencyResult, error) {
	return askNAS(p.share.MountPoint, func(point string) (result storagequalify.NASLatencyResult, _ error) {
		at, _ := nasMountAt(point)
		if _, err := freeBytes(point); err != nil { // wakes sleeping disks
			return result, err
		}
		for result.Samples < nasLatencySamples && ctx.Err() == nil {
			began := time.Now()
			if _, err := freeBytes(point); err != nil {
				return result, err
			}
			slowest := time.Since(began)
			if !at.readOnly {
				wrote, err := writeNASProbe(point)
				if err != nil {
					return result, err
				}
				slowest = max(slowest, wrote)
			}
			result.Worst = max(result.Worst, slowest)
			result.Samples++
		}
		return result, ctx.Err()
	})
}

// Remount unmounts the share, asks systemd to mount it while the NAS is out of
// reach, as at a start without it, and mounts it again. While it is unmounted
// the folder below is locked, so nothing an application saves without the NAS
// can land on the disk of the server.
func (p nasProbe) Remount(ctx context.Context, _ storagequalify.NASMount) (result storagequalify.NASRemountResult, returnErr error) {
	point := p.share.MountPoint
	users, err := p.users(ctx)
	if err != nil {
		return result, err
	}
	if len(users) != 0 {
		return result, fmt.Errorf("stop the applications that use a share of this NAS first: %s", strings.Join(users, ", "))
	}
	if _, err := run(ctx, "systemctl", "daemon-reload"); err != nil {
		return result, err
	}
	unit, err := mountUnit(ctx, point)
	if err != nil {
		return result, err
	}
	waits, err := bootWaitsFor(ctx, unit)
	if err != nil {
		return result, err
	}
	if _, automatic := optionValues(p.share.Options)["x-systemd.automount"]; automatic {
		trigger := strings.TrimSuffix(unit, ".mount") + ".automount"
		if _, err := run(ctx, "systemctl", "stop", trigger); err != nil {
			return result, err
		}
		defer func() {
			_, err := run(context.WithoutCancel(ctx), "systemctl", "start", trigger)
			returnErr = errors.Join(returnErr, err)
		}()
	}
	if _, err := run(ctx, "systemctl", "stop", unit); err != nil {
		return result, err
	}
	mountAgain := func() error {
		_, _ = run(context.WithoutCancel(ctx), "systemctl", "reset-failed", unit)
		_, err := run(context.WithoutCancel(ctx), "systemctl", "start", unit)
		if at, mounted := nasMountAt(point); err == nil && (!mounted || nasVolumeID(at.fsType, at.source) != p.share.VolumeID()) {
			err = errors.New("another share came back in its place")
		}
		return err
	}
	if _, mounted := mountAt(point); mounted {
		return result, errors.Join(errors.New("the share stayed mounted"), mountAgain())
	}
	if err := lockFolderBelow(ctx, point); err != nil {
		return result, errors.Join(err, mountAgain())
	}
	restore, err := p.silence(ctx)
	if err != nil {
		return result, errors.Join(err, mountAgain())
	}
	_, startErr := run(ctx, "systemctl", "start", unit)
	if err := restore(); err != nil {
		return result, errors.Join(err, mountAgain())
	}
	if startErr == nil {
		return result, errors.New("the share was mounted although the NAS was cut off, so a start without it could not be tried")
	}
	result.BootContinuesWithoutNAS = !waits
	if err := mountAgain(); err != nil {
		return result, err
	}
	_, err = askNAS(point, func(point string) (struct{}, error) { return struct{}{}, listOne(point) })
	result.Remounted = err == nil
	return result, err
}

// users lists the containers with any share of this NAS: cutting it off takes
// all of its shares away.
func (p nasProbe) users(ctx context.Context) ([]string, error) {
	listed, err := mountedFilesystems()
	if err != nil {
		return nil, err
	}
	var users []string
	for _, at := range parseMountInfo(listed) {
		address, err := netip.ParseAddr(optionValues(strings.Split(at.super, ","))["addr"])
		if nasProtocol(at.fsType) == "" || err != nil || address.Unmap() != p.share.address {
			continue
		}
		reading, above, err := containersReading(ctx, at.point)
		if err != nil {
			return nil, err
		}
		users = append(append(users, reading...), above...)
	}
	slices.Sort(users)
	return slices.Compact(users), nil
}

// bootWaitsFor asks systemd whether a target of the boot needs the mount or is
// held back by it.
func bootWaitsFor(ctx context.Context, unit string) (bool, error) {
	out, err := run(ctx, "systemctl", "show", unit, "--property=LoadState,Before,RequiredBy,RequisiteOf,BoundBy")
	if err != nil {
		return false, err
	}
	properties := map[string][]string{}
	for line := range strings.Lines(out) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		properties[name] = strings.Fields(value)
	}
	if !slices.Equal(properties["LoadState"], []string{"loaded"}) {
		return false, fmt.Errorf("systemd does not know %s", unit)
	}
	needed := slices.Concat(properties["RequiredBy"], properties["RequisiteOf"], properties["BoundBy"])
	held := slices.ContainsFunc(properties["Before"], func(name string) bool {
		return strings.HasSuffix(name, ".target") && name != "umount.target"
	})
	return held || len(needed) != 0, nil
}

// lockFolderBelow closes the empty folder a share is mounted over.
func lockFolderBelow(ctx context.Context, point string) error {
	entries, err := os.ReadDir(point)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("the folder %s holds files of its own below the share; move them away first", point)
	}
	if err := os.Chmod(point, 0); err != nil && !errors.Is(err, os.ErrPermission) { // #nosec G302 -- deliberately closed; the share brings its own mode.
		return err
	}
	if _, err := run(ctx, "chattr", "+i", point); err != nil {
		return fmt.Errorf("the folder below the share could not be locked, so data could land on the disk of the server without the NAS: %w", err)
	}
	return nil
}

func (p nasProbe) Outage(ctx context.Context, _ storagequalify.NASMount) (storagequalify.NASOutageResult, error) {
	var result storagequalify.NASOutageResult
	point := p.share.MountPoint
	restore, err := p.silence(ctx)
	if err != nil {
		return result, err
	}
	began := time.Now()
	_, asked := askNAS(point, freeBytes)
	result.Within = time.Since(began)
	if err := restore(); err != nil {
		return result, err
	}
	if asked == nil {
		return result, errors.New("the NAS still answered while it was cut off, so an outage could not be tried")
	}
	result.Detected = result.Within < nasAnswerLimit
	// The connection was dropped; the share has to be usable again by itself.
	for deadline := time.Now().Add(nasAnswerLimit); ; {
		if _, err := askNAS(point, freeBytes); err == nil {
			return result, nil
		} else if time.Now().After(deadline) {
			return result, fmt.Errorf("the share did not come back after the outage: %w", err)
		}
		time.Sleep(time.Second)
	}
}

// silence drops everything the NAS sends over the ports of the share, which is
// what a NAS that lost its power looks like. Nothing else of that machine is
// touched. The rule carries its own end, so it cannot outlive a killed command.
func (p nasProbe) silence(ctx context.Context) (restore func() error, _ error) {
	tool := "iptables"
	if p.share.address.Is6() {
		tool = "ip6tables"
	}
	rule := []string{"INPUT", "--source", p.share.address.WithZone("").String(), "--protocol", "tcp", "--match", "multiport", "--source-ports", p.share.ports,
		"--match", "time", "--datestop", time.Now().UTC().Add(nasSilence).Format("2006-01-02T15:04:05"),
		"--match", "comment", "--comment", "stackkit-nas-check", "--jump", "DROP"}
	if _, err := run(ctx, tool, append([]string{"--wait", "10", "--insert"}, rule...)...); err != nil {
		return nil, fmt.Errorf("an outage of the NAS could not be tried: %w", err)
	}
	return func() error {
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, err := run(undo, tool, append([]string{"--wait", "10", "--delete"}, rule...)...)
		return err
	}, nil
}

// checkNAS is Check for a share: it is still that share, it answers and, unless
// the data is only read, it can be written and has room.
func (h BindingHost) checkNAS(binding Binding, at mount) BindingCheck {
	if nasProtocol(at.fsType) == "" || nasVolumeID(at.fsType, at.source) != binding.VolumeID {
		return BindingCheck{Health: BindingWrongIdentity, Reason: "another share is mounted in its place"}
	}
	free, err := askNAS(at.point, h.FreeBytes)
	if err != nil {
		return BindingCheck{Health: BindingLost, Reason: "the NAS does not answer: " + err.Error()}
	}
	switch {
	case binding.ReadOnly:
		return BindingCheck{Health: BindingHealthy}
	case at.readOnly:
		return BindingCheck{Health: BindingReadOnly, Reason: "the share can only be read right now"}
	case free < spaceReserve:
		return BindingCheck{Health: BindingFull, Reason: fmt.Sprintf("the share is full: %s is free", FormatBytes(free)), FreeBytes: free}
	}
	check, err := askNAS(at.point, func(point string) (BindingCheck, error) { return probeBinding(binding, point), nil })
	if err != nil {
		return BindingCheck{Health: BindingLost, Reason: err.Error()}
	}
	check.FreeBytes = free
	return check
}
