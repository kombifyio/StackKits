package commands

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/homegraph"
)

const homeGraphBackupRequests = homeGraphMappingDir + "/backup-requests"

// Freeze the admitted command before planning normalizes its graph. An
// adoption includes the confirmed plan, previous confirmation and choices.
// A sync includes the household, revision, leader and explicit actions.
// The job id and live inventory are deliberately absent. A retry or a
// changed registry must not start another backup for the same operation.
func homeGraphBackupRequest[T homegraph.SyncRequest | homegraph.AdoptionRequest](workspace string, request T) func(string) (string, error) {
	data, err := json.Marshal(request)
	intent := sha256.Sum256(data)
	return func(installation string) (string, error) {
		if err != nil {
			return "", err
		}
		scope := sha256.Sum256(append(intent[:], installation...))
		return reserveHomeGraphBackup(workspace, hex.EncodeToString(scope[:]))
	}
}

// Called under the connector's output lock, only after admitting a write.
// Persist the nonce before sending. Neither a lost WebSocket response nor
// a crash before saving the mapping can turn a retry into a fresh request.
// The small per-intent files contain no graph, credentials or archive IDs.
func reserveHomeGraphBackup(workspace, scope string) (string, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return "", err
	}
	defer tx.Close()
	if err := tx.MkdirAll(homeGraphBackupRequests, 0o700); err != nil {
		return "", err
	}
	file := homeGraphBackupRequests + "/" + scope
	found, _, err := tx.Exists(file)
	if err != nil {
		return "", err
	}
	if !found {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", err
		}
		data := []byte(backupRequestRecord(scope, hex.EncodeToString(nonce[:])))
		// A crash or full disk must never publish half a reservation.
		// Never replace one that another caller has already committed.
		view, err := root.View(homeGraphBackupRequests)
		if err != nil {
			return "", err
		}
		if _, err := view.WriteAtomic0600NoReplace(scope, data); err != nil {
			return "", err
		}
	}
	for _, dir := range []string{homeGraphBackupRequests, homeGraphMappingDir, ".stackkit", "."} {
		if ok, err := tx.SyncDirectory(dir); err != nil || !ok {
			return "", errors.New("home graph backup request not durable")
		}
	}
	raw, info, err := tx.ReadStableBounded(file, 97)
	if err != nil || info.Mode().Perm()&0o077 != 0 || len(raw) != 97 || string(raw) != backupRequestRecord(scope, string(raw[65:])) {
		return "", errors.New("home graph backup request is not private or has changed")
	}
	if err := tx.VerifyPathIdentity(); err != nil {
		return "", err
	}
	return string(raw[65:]), nil
}

// Check the nonce as well as the intent. Even a single changed hex digit
// would otherwise turn a retry into a request for a second full archive.
func backupRequestRecord(scope, nonce string) string {
	return fmt.Sprintf("%x:%s", sha256.Sum256([]byte(scope+":"+nonce)), nonce)
}
