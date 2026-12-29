package servicecontrol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/rollout"
)

const (
	maxLogWindow       = 200
	maxLogMessageBytes = 4096
)

var errLogOutputBound = errors.New("service logs exceed the runtime output limit")

// The plan and runtime are resolved again for every read. A cursor only
// identifies a redacted line within that view and grants no access itself.
type logScope struct {
	Plan, Service, Adapter, Runtime, External string
}

func (scope logScope) cursor(entry LogEntry) string {
	data, err := json.Marshal(struct {
		Scope logScope
		Row   LogEntry
	}{scope, entry})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Compose and Coolify prefix timestamps with "container | ". Only trust the
// runtime position, never a date embedded in the application's message.
func logTimestamp(line string) (time.Time, bool) {
	first, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	if stamp, err := time.Parse(time.RFC3339Nano, first); err == nil {
		return stamp.UTC(), true
	}
	rest, found := strings.CutPrefix(strings.TrimLeft(rest, " \t"), "|")
	if !found {
		return time.Time{}, false
	}
	first, _, _ = strings.Cut(strings.TrimSpace(rest), " ")
	stamp, err := time.Parse(time.RFC3339Nano, first)
	return stamp.UTC(), err == nil
}

func (scope logScope) read(raw []byte, limit int, cursor string, fallback time.Time) ([]LogEntry, string, bool, error) {
	if len(raw) > maxServiceLogBytes {
		return nil, "", false, logOutputTooLarge()
	}
	lines := make([]LogEntry, 0, limit)
	truncated := false
	// Pairing codes span multiple lines. Redact them before splitting, and
	// redact each full message before cutting it to the wire size.
	for line := range strings.SplitSeq(rollout.RedactPairing(string(raw)), "\n") {
		if line == "" {
			continue
		}
		if len(lines) == maxServiceLogLines {
			return nil, "", false, logOutputTooLarge()
		}
		line = logging.RedactText(strings.ToValidUTF8(line, "\uFFFD"))
		if len(line) > maxLogMessageBytes {
			end := maxLogMessageBytes
			for !utf8.RuneStart(line[end]) {
				end--
			}
			line = line[:end]
			truncated = true
		}
		stamp, ok := logTimestamp(line)
		if !ok {
			stamp = fallback
		}
		lines = append(lines, LogEntry{Timestamp: stamp, Message: line})
	}

	// Docker limits each container separately. Merge before taking the
	// newest window and keep the order deterministic across equal times.
	slices.SortFunc(lines, func(a, b LogEntry) int {
		if byTime := a.Timestamp.Compare(b.Timestamp); byTime != 0 {
			return byTime
		}
		return strings.Compare(a.Message, b.Message)
	})
	if len(lines) > maxLogWindow {
		truncated = true
		lines = lines[len(lines)-maxLogWindow:]
	}

	end := len(lines)
	if cursor != "" {
		// If the anchor aged out, changed or is ambiguous, never replay a
		// newer page as history. A fresh read can begin a new window.
		end = -1
		for i, entry := range lines {
			if _, stable := logTimestamp(entry.Message); !stable || scope.cursor(entry) != cursor {
				continue
			}
			if end >= 0 {
				return []LogEntry{}, "", true, nil
			}
			end = i
		}
		if end < 0 {
			return []LogEntry{}, "", true, nil
		}
	}
	start := max(0, end-limit)
	next := ""
	if start > 0 {
		// The oldest returned line must be a stable, unique boundary.
		anchor := lines[start]
		_, stable := logTimestamp(anchor.Message)
		if stable && lines[start-1] != anchor && (start+1 == len(lines) || lines[start+1] != anchor) {
			next = scope.cursor(anchor)
		}
	}
	return lines[start:end], next, truncated || start > 0, nil
}

func logOutputTooLarge() error {
	return &Error{ReasonCode: ReasonRuntimeUnavailable, Message: errLogOutputBound.Error()}
}
