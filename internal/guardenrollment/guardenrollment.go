// Package guardenrollment reads the Homelab Guard enrollment of this node:
// the server and worker the Guard was enrolled for. StackKits never imports
// Homelab; it reads the enrollment file the Guard keeps on the host, so a
// credential or a link can be bound to this node's own Guard identity and
// never to one a request names.
package guardenrollment

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
)

// Paths are where a Guard keeps its enrollment; the newest one wins.
var Paths = []string{
	"/etc/homelab/agent-enrollment.json",
	"/var/lib/homelab/guard/agent-enrollment.json",
}

// ErrAbsent means this node has no readable Guard enrollment.
var ErrAbsent = errors.New("guardenrollment: this node has no Homelab Guard enrollment")

var ref = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// Enrollment is the Guard identity of this node.
type Enrollment struct {
	ServerID string `json:"server_id"`
	WorkerID string `json:"worker_id"`
}

// Identity is the Guard identity as one string: "guard:<server>/<worker>".
func (e Enrollment) Identity() string { return "guard:" + e.ServerID + "/" + e.WorkerID }

// ReadConnector selects the node's local authority, never a path or identity
// from the request. The split executor cannot see either daemon enrollment.
func ReadConnector() (Enrollment, error) {
	return readSplitOrEnrollment()
}

// ErrOtherRecord means the Guard verified another record than the one here.
var ErrOtherRecord = errors.New("guardenrollment: this server's record is not the one the Homelab Guard verified")

// ReadConnectorRecord is ReadConnector for a run of the split executor: the
// record read here has to be exactly the one it verified, named by its digest.
func ReadConnectorRecord(digest string) (Enrollment, error) {
	switch os.Getenv("HOMELAB_GUARD_EXECUTOR") {
	case "":
		if digest != "" {
			return Enrollment{}, ErrOtherRecord
		}
		return Read()
	case "1":
		return readExecutorRecord(digest)
	default:
		return Enrollment{}, ErrAbsent
	}
}

// ReadAgentLink selects the node's local authority for AGENT_LINK_INSTALL,
// never a path or identity from the request. Under the split executor
// (HOMELAB_GUARD_EXECUTOR=1), it reads only the root-owned pinned identity and
// never falls back to a daemon enrollment. Other operations continue to require
// Read.
func ReadAgentLink() (Enrollment, error) {
	return readSplitOrEnrollment()
}

func readSplitOrEnrollment() (Enrollment, error) {
	switch os.Getenv("HOMELAB_GUARD_EXECUTOR") {
	case "":
		return Read()
	case "1":
		return readExecutorIdentity()
	default:
		return Enrollment{}, ErrAbsent
	}
}

// Read returns the Guard enrollment of this node, or ErrAbsent.
func Read() (Enrollment, error) {
	// The Guard writes its state-directory copy when /etc is read-only.
	// Match hostidentity.LocateEnrollment, including primary on a tie.
	// A broken replacement cannot restore a previous authorization.
	var selected string
	var latest os.FileInfo
	for _, path := range Paths {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return Enrollment{}, ErrAbsent
		}
		if latest == nil || info.ModTime().After(latest.ModTime()) {
			selected, latest = path, info
		}
	}
	const limit = 64 << 10
	if latest == nil || latest.Size() > limit || latest.Mode().Perm() != 0600 {
		return Enrollment{}, ErrAbsent
	}
	file, err := os.Open(selected) //nolint:gosec // fixed Guard enrollment paths
	if err != nil {
		return Enrollment{}, ErrAbsent
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, latest) || info.Mode() != 0600 {
		return Enrollment{}, ErrAbsent
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	defer clear(raw)
	var doc struct {
		Enrollment
		Data Enrollment `json:"data"`
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &doc) != nil {
		return Enrollment{}, ErrAbsent
	}
	enrollment := doc.Enrollment
	if enrollment == (Enrollment{}) {
		enrollment = doc.Data
	} else if doc.Data != (Enrollment{}) && doc.Data != enrollment {
		return Enrollment{}, ErrAbsent
	}
	if !ref.MatchString(enrollment.ServerID) || !ref.MatchString(enrollment.WorkerID) {
		return Enrollment{}, ErrAbsent
	}
	return enrollment, nil
}
