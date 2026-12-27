package resolvedplan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
)

const redactedValue = "<redacted>"

const maxPooledCanonicalBufBytes = 2 << 20

var canonicalBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 4096))
	},
}

func getCanonicalBuf() *bytes.Buffer {
	buf := canonicalBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func putCanonicalBuf(buf *bytes.Buffer) {
	if buf.Cap() <= maxPooledCanonicalBufBytes {
		buf.Reset()
		canonicalBufPool.Put(buf)
	}
}

var (
	compactKeyReplacer = strings.NewReplacer("_", "", "-", "")
	setSemanticKeys    = map[string]struct{}{
		"access": {}, "actionAllowlist": {}, "addons": {}, "allowedAuthorityKinds": {},
		"allowedActions": {}, "allowedExposures": {}, "allowedFlows": {}, "allowedMethods": {}, "allowedModes": {}, "allowedOriginKinds": {}, "allowedSiteKinds": {},
		"allowedStrategies": {}, "allowedTargets": {}, "artifactRefs": {}, "artifacts": {},
		"authorityKinds": {}, "blockers": {}, "capabilities": {}, "compatibleRendererRefs": {}, "componentRefs": {}, "components": {}, "conflicts": {}, "dataClasses": {},
		"backendPools": {}, "defaults": {}, "defaultForSiteKinds": {}, "disable": {}, "edgeKinds": {},
		"enable": {}, "evidence": {}, "evidenceGateRefs": {}, "evidenceScenarios": {},
		"daemonBindings": {}, "providesInterfaces": {}, "requiresInterfaces": {}, "providerBindings": {}, "privilegedInterfaceApprovals": {}, "scopes": {},
		"expectedStatuses": {}, "forbidden": {}, "health": {}, "healthGateRefs": {},
		"dependsOn": {}, "members": {}, "methods": {}, "moduleRefs": {}, "modules": {}, "networkFlows": {}, "networkRefs": {},
		"nodeRefs": {}, "nodes": {}, "optional": {}, "outputBindings": {}, "outputs": {}, "peerSiteRefs": {},
		"placement": {}, "privileges": {}, "providers": {}, "provides": {}, "publications": {},
		"refs": {}, "required": {}, "requiredCapabilities": {}, "requiredRealizations": {}, "requiredRefs": {}, "requiredSiteKinds": {}, "requires": {}, "roles": {}, "routes": {},
		"inputBindings": {}, "planInputRefs": {}, "publicInputRefs": {}, "renderUnits": {}, "runtimeListeners": {}, "secretInputRefs": {}, "secretInputs": {}, "secretRefs": {}, "serviceControls": {}, "serviceEndpoints": {}, "siteRefs": {}, "sites": {}, "sourceKinds": {}, "sourceRouteRefs": {}, "sourceServiceRefs": {},
		"supportedKits": {}, "supportedSiteKinds": {}, "volumes": {}, "warnings": {},
	}
)

// isSecretRef matches `^(secret|vault|doppler|homelab)://.+$` without regex
// overhead (RE2 `.` matches every byte/rune except `\n`).
func isSecretRef(value string) bool {
	var rest string
	switch {
	case strings.HasPrefix(value, "secret://"):
		rest = value[len("secret://"):]
	case strings.HasPrefix(value, "vault://"):
		rest = value[len("vault://"):]
	case strings.HasPrefix(value, "doppler://"):
		rest = value[len("doppler://"):]
	case strings.HasPrefix(value, "homelab://"):
		rest = value[len("homelab://"):]
	default:
		return false
	}
	return len(rest) > 0 && strings.IndexByte(rest, '\n') < 0
}

// isCanonicalSHA256 matches `^sha256:[0-9a-f]{64}$` without regex overhead.
func isCanonicalSHA256(value string) bool {
	if len(value) != 71 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	for i := 7; i < 71; i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func bytesReader(data []byte) io.Reader { return bytes.NewReader(data) }

func canonicalHash(value any, redactSecrets bool) (string, error) {
	buf := getCanonicalBuf()
	defer putCanonicalBuf(buf)
	if err := encodeCanonicalJSON(buf, value, redactSecrets, ""); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func canonicalJSON(value any, redactSecrets bool) ([]byte, error) {
	buf := getCanonicalBuf()
	defer putCanonicalBuf(buf)
	if err := encodeCanonicalJSON(buf, value, redactSecrets, ""); err != nil {
		return nil, err
	}
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out, nil
}

func canonicalEqual(left, right any) (bool, error) {
	leftBuf := getCanonicalBuf()
	defer putCanonicalBuf(leftBuf)
	if err := encodeCanonicalJSON(leftBuf, left, false, ""); err != nil {
		return false, err
	}
	rightBuf := getCanonicalBuf()
	defer putCanonicalBuf(rightBuf)
	if err := encodeCanonicalJSON(rightBuf, right, false, ""); err != nil {
		return false, err
	}
	return bytes.Equal(leftBuf.Bytes(), rightBuf.Bytes()), nil
}

func normalizeJSON(value any, redactSecrets bool, key string) (any, error) {
	if redactSecrets && key != "" {
		switch classifySecretKey(key) {
		case keyClassSecretRefContainer:
			return normalizeSecretReferenceContainer(value)
		case keyClassSecretDeclaration:
			// Declaration containers carry slot/source identity, not credential
			// material. Preserve their complete structure in the contract hash even
			// when a target key such as DB_PASSWORD is intentionally secret-shaped.
			return normalizeJSON(value, false, key)
		case keyClassSecretValue:
			return normalizeSecretValue(value)
		}
	}

	switch typed := value.(type) {
	case nil, bool, string, json.Number, float64, float32,
		int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return typed, nil
	case map[string]any:
		result := make(map[string]any, len(typed))
		for childKey, childVal := range typed {
			child, err := normalizeJSON(childVal, redactSecrets, childKey)
			if err != nil {
				return nil, err
			}
			result[childKey] = child
		}
		alignFleetLifecycleMembership(result)
		return result, nil
	case []any:
		result := make([]any, len(typed))
		for i := range typed {
			child, err := normalizeJSON(typed[i], redactSecrets, key)
			if err != nil {
				return nil, err
			}
			result[i] = child
		}
		if len(result) > 1 {
			if _, isSet := setSemanticKeys[key]; isSet {
				scratch := getCanonicalBuf()
				defer putCanonicalBuf(scratch)
				type setItem struct {
					val   any
					start int
					end   int
				}
				items := make([]setItem, len(result))
				for i, v := range result {
					start := scratch.Len()
					if err := encodeCanonicalJSON(scratch, v, false, ""); err != nil {
						encoded, _ := json.Marshal(v)
						scratch.Write(encoded)
					}
					items[i] = setItem{val: v, start: start, end: scratch.Len()}
				}
				raw := scratch.Bytes()
				slices.SortStableFunc(items, func(a, b setItem) int {
					return bytes.Compare(raw[a.start:a.end], raw[b.start:b.end])
				})
				for i := range items {
					result[i] = items[i].val
				}
			}
		}
		return result, nil
	default:
		if namedMap, ok := unwrapNamedMap(value); ok {
			if namedMap == nil {
				return nil, nil
			}
			if isGenericJSONValue(namedMap) {
				return normalizeJSON(namedMap, redactSecrets, key)
			}
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("canonical JSON marshal: %w", err)
		}
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.UseNumber()
		var generic any
		if err := decoder.Decode(&generic); err != nil {
			return nil, fmt.Errorf("canonical JSON decode: %w", err)
		}
		return normalizeJSON(generic, redactSecrets, key)
	}
}

func sortStringsUnique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
