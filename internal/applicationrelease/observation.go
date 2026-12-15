package applicationrelease

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
)

// FindManaged locates a lost reply by the digest of the original grant, never
// by release version, timestamp or a guessed operation ID. Only the newest
// attempt for the workload can describe the current installation. Every
// candidate goes through the same confined, owner-verified read as --status.
func FindManaged(ctx context.Context, workspace, workload, capabilityDigest string) (Record, error) {
	var match Record
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return Record{}, err
	}
	defer root.Close()
	dir, err := root.Open(Directory)
	if err != nil {
		return Record{}, err
	}
	defer dir.Close()
	var ambiguousLatest bool
	var newest Record
	count := 0
	for {
		names, readErr := dir.Readdirnames(32)
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return Record{}, err
			}
			count++
			if count > 4096 {
				return Record{}, errors.New("applicationrelease: observation history limit reached")
			}
			if !strings.HasPrefix(name, "release."+workload+".") || !strings.HasSuffix(name, ".json") {
				continue
			}
			record, err := Read(workspace, strings.TrimSuffix(name, ".json"))
			if err != nil {
				return Record{}, err
			}
			if record.WorkloadRef != workload {
				return Record{}, errors.New("applicationrelease: inconsistent workload identity")
			}
			if record.Managed != nil && record.Managed.CapabilitySHA256 == capabilityDigest {
				if match.OperationID != "" {
					return Record{}, errors.New("applicationrelease: ambiguous managed release")
				}
				match = record
			}
			if newest.OperationID == "" || record.CreatedAt.After(newest.CreatedAt) {
				newest = record
				ambiguousLatest = false
			} else if record.CreatedAt.Equal(newest.CreatedAt) {
				ambiguousLatest = true
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return Record{}, readErr
		}
	}
	if match.OperationID == "" || match.OperationID != newest.OperationID || ambiguousLatest {
		return Record{}, errors.New("applicationrelease: no unique current managed release")
	}
	return match, nil
}
