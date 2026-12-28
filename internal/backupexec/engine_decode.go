package backupexec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

func parseRepositoryStatusJSON(out string) (RepositoryStatus, error) {
	var row struct {
		Configured bool            `json:"configured"`
		ConfigFile string          `json:"configFile"`
		Storage    json.RawMessage `json:"storage"`
	}
	if err := decodePTYJSONObject(out, &row); err != nil {
		return RepositoryStatus{}, fmt.Errorf("parse kopia repository status: %w", err)
	}
	status := RepositoryStatus{
		Configured: row.Configured,
		ConfigFile: row.ConfigFile,
	}
	if len(row.Storage) > 0 {
		var storage struct {
			Type   string `json:"type"`
			Config struct {
				Path           string `json:"path"`
				Endpoint       string `json:"endpoint"`
				Bucket         string `json:"bucket"`
				Prefix         string `json:"prefix"`
				Region         string `json:"region"`
				DoNotUseTLS    bool   `json:"doNotUseTLS"`
				DoNotVerifyTLS bool   `json:"doNotVerifyTLS"`
			} `json:"config"`
		}
		if err := json.Unmarshal(row.Storage, &storage); err != nil {
			return RepositoryStatus{}, fmt.Errorf("parse kopia repository storage: %w", err)
		}
		status.Storage = storage.Type
		status.StoragePath = storage.Config.Path
		status.S3Endpoint, status.S3Bucket = storage.Config.Endpoint, storage.Config.Bucket
		status.S3Prefix, status.S3Region = storage.Config.Prefix, storage.Config.Region
		status.InsecureTLS = storage.Config.DoNotUseTLS || storage.Config.DoNotVerifyTLS
	}
	status.Configured = status.Configured || strings.TrimSpace(status.ConfigFile) != ""
	return status, nil
}

// ParseSnapshots decodes Kopia's `snapshot list --json` output into the
// engine's snapshot shape. Unknown fields are ignored so Kopia schema drift
// degrades gracefully.
func ParseSnapshots(raw string) ([]Snapshot, error) {
	var rows []snapshotJSONRow
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil, err
	}
	snapshots := make([]Snapshot, 0, len(rows))
	for _, row := range rows {
		snapshot, err := row.snapshot()
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

// ParseSnapshotCreate decodes the single object emitted by
// `kopia snapshot create --json`.
func ParseSnapshotCreate(raw string) (Snapshot, error) {
	var row snapshotJSONRow
	if err := decodePTYJSONObject(raw, &row); err != nil {
		return Snapshot{}, err
	}
	return row.snapshot()
}

type snapshotJSONRow struct {
	ID          string   `json:"id"`
	Description string   `json:"description"`
	Pins        []string `json:"pins"`
	Source      struct {
		Path string `json:"path"`
		Host string `json:"host"`
	} `json:"source"`
	Tags      map[string]string `json:"tags"`
	StartTime time.Time         `json:"startTime"`
	EndTime   time.Time         `json:"endTime"`
	Stats     struct {
		TotalSize int64 `json:"totalSize"`
	} `json:"stats"`
	RootEntry struct {
		Summary *struct {
			Size  *int64 `json:"size"`
			Files int64  `json:"files"`
			Dirs  int64  `json:"dirs"`
		} `json:"summ"`
	} `json:"rootEntry"`
	// Incomplete is Kopia's reason why a snapshot does not hold its whole source.
	Incomplete string `json:"incomplete"`
}

func (row snapshotJSONRow) snapshot() (Snapshot, error) {
	if strings.TrimSpace(row.ID) == "" {
		return Snapshot{}, fmt.Errorf("snapshot create result has no id")
	}
	if row.Incomplete != "" {
		return Snapshot{}, fmt.Errorf("snapshot is incomplete")
	}
	totalSize := row.Stats.TotalSize
	var restored *RestoredSize
	if summary := row.RootEntry.Summary; summary != nil && summary.Size != nil {
		// Kopia 0.18.2 includes cached symlink targets in list statistics
		// but omits statistics on create. Both commands return the same
		// manifest size, including zero. The signed receipt needs that value.
		totalSize = *summary.Size
		if summary.Files >= 0 && summary.Dirs >= 0 {
			restored = &RestoredSize{Bytes: totalSize, Entries: summary.Files + summary.Dirs}
		}
	}
	if totalSize < 0 || row.Stats.TotalSize < 0 {
		return Snapshot{}, errors.New("snapshot has a negative size")
	}
	return Snapshot{
		ID:          row.ID,
		SourcePath:  row.Source.Path,
		SourceHost:  row.Source.Host,
		Description: row.Description,
		OperationID: row.Tags["tag:stackkit.operation"],
		Pins:        slices.Clone(row.Pins),
		StartTime:   row.StartTime,
		EndTime:     row.EndTime,
		TotalSize:   totalSize,
		Restored:    restored,
	}, nil
}

func parseSnapshotListPTY(raw string) ([]Snapshot, error) {
	var rows []snapshotJSONRow
	if err := decodePTYJSONValue(raw, '[', &rows); err != nil {
		return nil, err
	}
	snapshots := make([]Snapshot, 0, len(rows))
	for _, row := range rows {
		if row.Incomplete != "" {
			continue
		}
		snapshot, err := row.snapshot()
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

func decodePTYJSONObject(raw string, destination any) error {
	return decodePTYJSONValue(raw, '{', destination)
}

var ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

func decodePTYJSONValue(raw string, opening byte, destination any) error {
	raw = ansiEscapePattern.ReplaceAllString(raw, "")
	offset := strings.IndexByte(raw, opening)
	if offset < 0 {
		return fmt.Errorf("kopia PTY output has no JSON value")
	}
	if err := validatePTYPrefix(raw[:offset]); err != nil {
		return err
	}

	decoder := json.NewDecoder(strings.NewReader(raw[offset:]))
	var payload json.RawMessage
	if err := decoder.Decode(&payload); err != nil {
		return fmt.Errorf("decode kopia PTY JSON: %w", err)
	}
	if len(payload) == 0 || payload[0] != opening {
		return fmt.Errorf("kopia PTY JSON has unexpected shape")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("kopia PTY output contains trailing data")
	}
	if err := json.Unmarshal(payload, destination); err != nil {
		return fmt.Errorf("decode kopia PTY JSON shape: %w", err)
	}
	return nil
}

func validatePTYPrefix(prefix string) error {
	prefix = strings.ReplaceAll(prefix, "\r", "\n")
	for _, line := range strings.Split(prefix, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "Enter password to open repository:"):
		case strings.HasPrefix(line, "Snapshotting "):
		case strings.Contains(line, " hashing,") && strings.Contains(line, " uploaded "):
		default:
			return fmt.Errorf("kopia PTY output contains unexpected prefix")
		}
	}
	return nil
}
