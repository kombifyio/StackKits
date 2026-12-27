package providerexecutor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

func validateIdentifier(name, value string) error {
	if containsControlOrFormat(value) {
		return invalidCommand("%s must not contain control or format characters", name)
	}
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxIdentifierBytes {
		return invalidCommand("%s invalid or missing", name)
	}
	return nil
}

func validateLookupRef(name, value, scheme string) error {
	if containsControlOrFormat(value) {
		return invalidCommand("%s must not contain control or format characters", name)
	}
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxLookupRefBytes {
		return invalidCommand("%s invalid or missing", name)
	}
	// Lookup references must be hierarchical server-side identifiers. Rejecting
	// opaque URIs and all escaping keeps raw tokens/credentials out of the
	// command envelope rather than merely excluding URI userinfo.
	if strings.Contains(value, "%") || strings.Contains(value, "#") {
		return invalidCommand("%s must not contain URI escapes or fragment delimiters", name)
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != scheme || parsed.Opaque != "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawPath != "" ||
		parsed.Host == "" || parsed.Port() != "" || parsed.Host != parsed.Hostname() {
		return invalidCommand("%s must be a hierarchical %s server lookup reference without credentials, query, fragment, port, or escapes", name, scheme)
	}
	if err := validateLookupHost(parsed.Host); err != nil {
		return invalidCommand("%s invalid lookup host: %v", name, err)
	}
	if err := validateLookupPath(parsed.Path); err != nil {
		return invalidCommand("%s invalid lookup path: %v", name, err)
	}
	return nil
}

const (
	maxLookupHostLength    = 253
	maxLookupSegmentLength = 128
)

func validateLookupHost(host string) error {
	if len(host) == 0 || len(host) > maxLookupHostLength {
		return errors.New("host length")
	}
	for _, segment := range strings.Split(host, ".") {
		if err := validateLookupSegment(segment, 63); err != nil {
			return err
		}
	}
	return nil
}

func validateLookupPath(path string) error {
	if path == "" || path == "/" || !strings.HasPrefix(path, "/") {
		return errors.New("path required")
	}
	for _, segment := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if err := validateLookupSegment(segment, maxLookupSegmentLength); err != nil {
			return err
		}
	}
	return nil
}

func validateLookupSegment(segment string, maximum int) error {
	if segment == "" || segment == "." || segment == ".." || len(segment) > maximum {
		return errors.New("empty, dot, or oversized segment")
	}
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if c > 0x7f || !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || (i > 0 && (c == '.' || c == '_' || c == '-'))) {
			return errors.New("segment must match [A-Za-z0-9][A-Za-z0-9._-]*")
		}
	}
	return nil
}

func containsControlOrFormat(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

func validDigest(value string) bool {
	if !strings.HasPrefix(value, digestPrefix) || len(value) != len(digestPrefix)+sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, digestPrefix))
	return err == nil
}

func validJSONInteger(value uint64) bool {
	return value > 0 && value <= MaxJSONSafeInteger
}

func validateContext(ctx context.Context) error {
	if ctx == nil {
		return invalidReceipt("validation context required")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: validation context: %w", ErrInvalidReceipt, err)
	}
	return nil
}

func isNilEvidenceVerifier(verifier EvidenceVerifier) bool {
	if verifier == nil {
		return true
	}
	value := reflect.ValueOf(verifier)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func normalizeResourceGenerationID(value string) string {
	value = strings.TrimSpace(value)
	parsed, err := uuid.Parse(value)
	if err != nil || parsed == uuid.Nil {
		return value
	}
	return parsed.String()
}

func validResourceGenerationID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed != uuid.Nil && parsed.String() == value
}

func validOperation(value Operation) bool {
	if managedOnlyOperation(value) {
		return true
	}
	switch value {
	case OperationPlan, OperationProvision, OperationObserve, OperationReconcile, OperationDecommission:
		return true
	default:
		return false
	}
}

func validStatus(value Status) bool {
	switch value {
	case StatusPending, StatusSucceeded, StatusFailed, StatusDenied:
		return true
	default:
		return false
	}
}

func validObservation(value ObservationState) bool {
	return value == ObservationPresent || value == ObservationAbsent || value == ObservationUnknown
}

func validObservationCleanup(observation ObservationState, cleanup CleanupState) bool {
	switch observation {
	case ObservationPresent:
		return cleanup == CleanupRequired || cleanup == CleanupPending || cleanup == CleanupBlocked
	case ObservationAbsent:
		return cleanup == CleanupComplete || cleanup == CleanupNotRequired
	case ObservationUnknown:
		return cleanup == CleanupRequired || cleanup == CleanupPending || cleanup == CleanupBlocked
	default:
		return false
	}
}

func validCode(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 160 {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return !strings.HasPrefix(value, "provider.") || IsProviderReasonCode(value)
}

func invalidCommand(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidCommand, fmt.Sprintf(format, args...))
}

func invalidReceipt(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidReceipt, fmt.Sprintf(format, args...))
}
