package resolvedplan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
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

func unwrapNamedMap(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case KitDefinition:
		return map[string]any(typed), true
	case StackSpecV2:
		return map[string]any(typed), true
	case InventoryFacts:
		return map[string]any(typed), true
	case ExternalHostBinding:
		return map[string]any(typed), true
	case HostConformanceReceipt:
		return map[string]any(typed), true
	case HomeAccessRequirement:
		return map[string]any(typed), true
	case ExternalHomeAccessBinding:
		return map[string]any(typed), true
	case BackupTargetRequirement:
		return map[string]any(typed), true
	case ExternalBackupTargetBinding:
		return map[string]any(typed), true
	case HomeBackupTargetRequirement:
		return map[string]any(typed), true
	case ExternalHomeBackupTargetBinding:
		return map[string]any(typed), true
	case FederationLinkRequirement:
		return map[string]any(typed), true
	case ExternalFederationLinkBinding:
		return map[string]any(typed), true
	case CapabilityContract:
		return map[string]any(typed), true
	case CapabilityProvider:
		return map[string]any(typed), true
	case AddOnContract:
		return map[string]any(typed), true
	case ModuleContract:
		return map[string]any(typed), true
	case WorkloadContract:
		return map[string]any(typed), true
	case ApplicationLifecycleContract:
		return map[string]any(typed), true
	case PrivilegedInterfaceApproval:
		return map[string]any(typed), true
	case PlanArtifactContract:
		return map[string]any(typed), true
	case RILActionPrimitiveContract:
		return map[string]any(typed), true
	case RILActionExecutorContract:
		return map[string]any(typed), true
	case ResolvedPlan:
		return map[string]any(typed), true
	default:
		return nil, false
	}
}

// isGenericJSONValue reports whether v and its entire subtree consist solely of
// non-nil generic JSON containers (map[string]any, []any) and JSON scalar
// values (nil, bool, string, syntactically valid json.Number, finite float64).
// Named map types, typed slices/maps, nil maps/slices, invalid json.Number,
// NaN/Inf and other Go types return false so callers keep the exact
// json.Marshal -> UseNumber decode round-trip semantics, including its errors.
func isGenericJSONValue(v any) bool {
	switch typed := v.(type) {
	case nil, bool, string:
		return true
	case json.Number:
		return isValidJSONNumber(string(typed))
	case float64:
		return !math.IsNaN(typed) && !math.IsInf(typed, 0)
	case map[string]any:
		if typed == nil {
			return false
		}
		for _, child := range typed {
			if !isGenericJSONValue(child) {
				return false
			}
		}
		return true
	case []any:
		if typed == nil {
			return false
		}
		for _, child := range typed {
			if !isGenericJSONValue(child) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func writeCanonicalString(dst *bytes.Buffer, s string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			encoded, _ := json.Marshal(s)
			dst.Write(encoded)
			return
		}
	}
	dst.WriteByte('"')
	dst.WriteString(s)
	dst.WriteByte('"')
}

func isValidJSONNumber(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[i] == '-' {
		i++
		if i == len(s) {
			return false
		}
	}
	if s[i] == '0' {
		i++
	} else if s[i] >= '1' && s[i] <= '9' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i == len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if i == len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	return i == len(s)
}

func encodeCanonicalJSON(dst *bytes.Buffer, value any, redactSecrets bool, key string) error {
	if redactSecrets && key != "" {
		switch classifySecretKey(key) {
		case keyClassSecretRefContainer:
			return encodeSecretReferenceContainer(dst, value)
		case keyClassSecretDeclaration:
			return encodeCanonicalJSON(dst, value, false, key)
		case keyClassSecretValue:
			return encodeSecretValue(dst, value)
		}
	}

	switch typed := value.(type) {
	case nil:
		dst.WriteString("null")
		return nil
	case bool:
		if typed {
			dst.WriteString("true")
		} else {
			dst.WriteString("false")
		}
		return nil
	case string:
		writeCanonicalString(dst, typed)
		return nil
	case json.Number:
		s := string(typed)
		if isValidJSONNumber(s) {
			dst.WriteString(s)
			return nil
		}
		encoded, err := json.Marshal(typed)
		if err != nil {
			return err
		}
		dst.Write(encoded)
		return nil
	case int:
		var numBuf [24]byte
		dst.Write(strconv.AppendInt(numBuf[:0], int64(typed), 10))
		return nil
	case int8:
		var numBuf [24]byte
		dst.Write(strconv.AppendInt(numBuf[:0], int64(typed), 10))
		return nil
	case int16:
		var numBuf [24]byte
		dst.Write(strconv.AppendInt(numBuf[:0], int64(typed), 10))
		return nil
	case int32:
		var numBuf [24]byte
		dst.Write(strconv.AppendInt(numBuf[:0], int64(typed), 10))
		return nil
	case int64:
		var numBuf [24]byte
		dst.Write(strconv.AppendInt(numBuf[:0], typed, 10))
		return nil
	case uint:
		var numBuf [24]byte
		dst.Write(strconv.AppendUint(numBuf[:0], uint64(typed), 10))
		return nil
	case uint8:
		var numBuf [24]byte
		dst.Write(strconv.AppendUint(numBuf[:0], uint64(typed), 10))
		return nil
	case uint16:
		var numBuf [24]byte
		dst.Write(strconv.AppendUint(numBuf[:0], uint64(typed), 10))
		return nil
	case uint32:
		var numBuf [24]byte
		dst.Write(strconv.AppendUint(numBuf[:0], uint64(typed), 10))
		return nil
	case uint64:
		var numBuf [24]byte
		dst.Write(strconv.AppendUint(numBuf[:0], typed, 10))
		return nil
	case float32, float64:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return err
		}
		dst.Write(encoded)
		return nil
	case map[string]any:
		return encodeCanonicalMap(dst, typed, redactSecrets, nil)
	case []any:
		return encodeCanonicalSlice(dst, typed, redactSecrets, key, true)
	case []string:
		if typed == nil {
			dst.WriteString("null")
			return nil
		}
		return encodeCanonicalStringSlice(dst, typed, key)
	case map[string]string:
		if typed == nil {
			dst.WriteString("null")
			return nil
		}
		return encodeCanonicalStringMap(dst, typed, redactSecrets)
	default:
		if namedMap, ok := unwrapNamedMap(value); ok {
			if namedMap == nil {
				dst.WriteString("null")
				return nil
			}
			if isGenericJSONValue(namedMap) {
				return encodeCanonicalMap(dst, namedMap, redactSecrets, nil)
			}
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("canonical JSON marshal: %w", err)
		}
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.UseNumber()
		var generic any
		if err := decoder.Decode(&generic); err != nil {
			return fmt.Errorf("canonical JSON decode: %w", err)
		}
		return encodeCanonicalJSON(dst, generic, redactSecrets, key)
	}
}

type fleetLifecycleOverride struct {
	nodesBytes     []byte
	alignedMembers []any
}

func prepareFleetLifecycleAlignment(typed map[string]any, redactSecrets bool) (*fleetLifecycleOverride, *bytes.Buffer, error) {
	nodes, ok := typed["nodes"].([]any)
	if !ok || len(nodes) == 0 {
		return nil, nil, nil
	}
	lifecycle, ok := typed["fleetLifecycle"].(map[string]any)
	if !ok {
		return nil, nil, nil
	}
	membership, ok := lifecycle["membership"].(map[string]any)
	if !ok {
		return nil, nil, nil
	}
	members, ok := membership["members"].([]any)
	if !ok || len(members) != len(nodes) {
		return nil, nil, nil
	}

	membersByNodeRef := make(map[string]any, len(members))
	for _, rawMember := range members {
		member, ok := rawMember.(map[string]any)
		if !ok {
			return nil, nil, nil
		}
		nodeRef, ok := member["nodeRef"].(string)
		if !ok || nodeRef == "" {
			return nil, nil, nil
		}
		if _, duplicate := membersByNodeRef[nodeRef]; duplicate {
			return nil, nil, nil
		}
		membersByNodeRef[nodeRef] = rawMember
	}

	type nodeSpan struct {
		start  int
		end    int
		nodeID string
	}
	spans := make([]nodeSpan, len(nodes))
	scratch := getCanonicalBuf()
	for i, rawNode := range nodes {
		node, ok := rawNode.(map[string]any)
		if !ok {
			putCanonicalBuf(scratch)
			return nil, nil, nil
		}
		nodeID, ok := node["id"].(string)
		if !ok || nodeID == "" {
			putCanonicalBuf(scratch)
			return nil, nil, nil
		}
		if _, exists := membersByNodeRef[nodeID]; !exists {
			putCanonicalBuf(scratch)
			return nil, nil, nil
		}
		start := scratch.Len()
		if err := encodeCanonicalJSON(scratch, rawNode, redactSecrets, "nodes"); err != nil {
			putCanonicalBuf(scratch)
			return nil, nil, err
		}
		spans[i] = nodeSpan{start: start, end: scratch.Len(), nodeID: nodeID}
	}

	raw := scratch.Bytes()
	if len(spans) > 1 {
		slices.SortStableFunc(spans, func(a, b nodeSpan) int {
			return bytes.Compare(raw[a.start:a.end], raw[b.start:b.end])
		})
	}

	nodesBuf := getCanonicalBuf()
	nodesBuf.WriteByte('[')
	aligned := make([]any, len(spans))
	for i, span := range spans {
		if i > 0 {
			nodesBuf.WriteByte(',')
		}
		nodesBuf.Write(raw[span.start:span.end])
		aligned[i] = membersByNodeRef[span.nodeID]
	}
	nodesBuf.WriteByte(']')
	putCanonicalBuf(scratch)

	return &fleetLifecycleOverride{
		nodesBytes:     nodesBuf.Bytes(),
		alignedMembers: aligned,
	}, nodesBuf, nil
}

func sortedMapKeys[V any](m map[string]V, stack []string) []string {
	var keys []string
	if len(m) <= len(stack) {
		keys = stack[:0]
	} else {
		keys = make([]string, 0, len(m))
	}
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func encodeCanonicalMap(dst *bytes.Buffer, typed map[string]any, redactSecrets bool, alignedMembers []any) error {
	if len(typed) == 0 {
		dst.WriteString("{}")
		return nil
	}

	var fleetOverride *fleetLifecycleOverride
	if alignedMembers == nil {
		if _, hasFleet := typed["fleetLifecycle"]; hasFleet {
			if _, hasNodes := typed["nodes"]; hasNodes {
				var nodesBuf *bytes.Buffer
				var err error
				fleetOverride, nodesBuf, err = prepareFleetLifecycleAlignment(typed, redactSecrets)
				if err != nil {
					return err
				}
				if nodesBuf != nil {
					defer putCanonicalBuf(nodesBuf)
				}
			}
		}
	}

	var stackKeys [16]string
	keys := sortedMapKeys(typed, stackKeys[:])
	dst.WriteByte('{')
	for i, childKey := range keys {
		if i > 0 {
			dst.WriteByte(',')
		}
		writeCanonicalString(dst, childKey)
		dst.WriteByte(':')
		if fleetOverride != nil {
			if childKey == "nodes" {
				dst.Write(fleetOverride.nodesBytes)
				continue
			}
			if childKey == "fleetLifecycle" {
				if lc, ok := typed[childKey].(map[string]any); ok {
					if err := encodeFleetLifecycleMap(dst, lc, redactSecrets, fleetOverride.alignedMembers); err != nil {
						return err
					}
					continue
				}
			}
		}
		if alignedMembers != nil && childKey == "members" {
			if err := encodeCanonicalSlice(dst, alignedMembers, redactSecrets, childKey, false); err != nil {
				return err
			}
			continue
		}
		if err := encodeCanonicalJSON(dst, typed[childKey], redactSecrets, childKey); err != nil {
			return err
		}
	}
	dst.WriteByte('}')
	return nil
}

func encodeFleetLifecycleMap(dst *bytes.Buffer, lc map[string]any, redactSecrets bool, alignedMembers []any) error {
	var stackKeys [16]string
	keys := sortedMapKeys(lc, stackKeys[:])
	dst.WriteByte('{')
	for i, childKey := range keys {
		if i > 0 {
			dst.WriteByte(',')
		}
		writeCanonicalString(dst, childKey)
		dst.WriteByte(':')
		if childKey == "membership" {
			if membership, ok := lc[childKey].(map[string]any); ok {
				if err := encodeCanonicalMap(dst, membership, redactSecrets, alignedMembers); err != nil {
					return err
				}
				continue
			}
		}
		if err := encodeCanonicalJSON(dst, lc[childKey], redactSecrets, childKey); err != nil {
			return err
		}
	}
	dst.WriteByte('}')
	return nil
}

func encodeCanonicalStringMap(dst *bytes.Buffer, typed map[string]string, redactSecrets bool) error {
	if len(typed) == 0 {
		dst.WriteString("{}")
		return nil
	}
	var stackKeys [16]string
	keys := sortedMapKeys(typed, stackKeys[:])
	dst.WriteByte('{')
	for i, childKey := range keys {
		if i > 0 {
			dst.WriteByte(',')
		}
		writeCanonicalString(dst, childKey)
		dst.WriteByte(':')
		if redactSecrets && childKey != "" {
			if err := encodeCanonicalJSON(dst, typed[childKey], true, childKey); err != nil {
				return err
			}
		} else {
			writeCanonicalString(dst, typed[childKey])
		}
	}
	dst.WriteByte('}')
	return nil
}

type encodedSpan struct {
	start int
	end   int
}

func encodeCanonicalSlice(dst *bytes.Buffer, typed []any, redactSecrets bool, key string, allowSetSort bool) error {
	if len(typed) == 0 {
		dst.WriteString("[]")
		return nil
	}
	if len(typed) > 1 && allowSetSort {
		if _, isSet := setSemanticKeys[key]; isSet {
			scratch := getCanonicalBuf()
			defer putCanonicalBuf(scratch)
			var stackSpans [16]encodedSpan
			var spans []encodedSpan
			if len(typed) <= len(stackSpans) {
				spans = stackSpans[:len(typed)]
			} else {
				spans = make([]encodedSpan, len(typed))
			}
			for i, elem := range typed {
				start := scratch.Len()
				if err := encodeCanonicalJSON(scratch, elem, redactSecrets, key); err != nil {
					return err
				}
				spans[i] = encodedSpan{start: start, end: scratch.Len()}
			}
			raw := scratch.Bytes()
			slices.SortStableFunc(spans, func(a, b encodedSpan) int {
				return bytes.Compare(raw[a.start:a.end], raw[b.start:b.end])
			})
			dst.WriteByte('[')
			for i, span := range spans {
				if i > 0 {
					dst.WriteByte(',')
				}
				dst.Write(raw[span.start:span.end])
			}
			dst.WriteByte(']')
			return nil
		}
	}
	dst.WriteByte('[')
	for i, elem := range typed {
		if i > 0 {
			dst.WriteByte(',')
		}
		if err := encodeCanonicalJSON(dst, elem, redactSecrets, key); err != nil {
			return err
		}
	}
	dst.WriteByte(']')
	return nil
}

func encodeCanonicalStringSlice(dst *bytes.Buffer, typed []string, key string) error {
	if len(typed) == 0 {
		dst.WriteString("[]")
		return nil
	}
	if len(typed) > 1 {
		if _, isSet := setSemanticKeys[key]; isSet {
			scratch := getCanonicalBuf()
			defer putCanonicalBuf(scratch)
			var stackSpans [16]encodedSpan
			var spans []encodedSpan
			if len(typed) <= len(stackSpans) {
				spans = stackSpans[:len(typed)]
			} else {
				spans = make([]encodedSpan, len(typed))
			}
			for i, elem := range typed {
				start := scratch.Len()
				writeCanonicalString(scratch, elem)
				spans[i] = encodedSpan{start: start, end: scratch.Len()}
			}
			raw := scratch.Bytes()
			slices.SortStableFunc(spans, func(a, b encodedSpan) int {
				return bytes.Compare(raw[a.start:a.end], raw[b.start:b.end])
			})
			dst.WriteByte('[')
			for i, span := range spans {
				if i > 0 {
					dst.WriteByte(',')
				}
				dst.Write(raw[span.start:span.end])
			}
			dst.WriteByte(']')
			return nil
		}
	}
	dst.WriteByte('[')
	for i, elem := range typed {
		if i > 0 {
			dst.WriteByte(',')
		}
		writeCanonicalString(dst, elem)
	}
	dst.WriteByte(']')
	return nil
}

func encodeSecretValue(dst *bytes.Buffer, value any) error {
	switch typed := value.(type) {
	case string:
		if isSecretRef(typed) || typed == "{{clientSecret}}" {
			writeCanonicalString(dst, typed)
			return nil
		}
		writeCanonicalString(dst, redactedValue)
		return nil
	case []any:
		dst.WriteByte('[')
		for i, child := range typed {
			if i > 0 {
				dst.WriteByte(',')
			}
			if err := encodeSecretValue(dst, child); err != nil {
				return err
			}
		}
		dst.WriteByte(']')
		return nil
	case nil:
		dst.WriteString("null")
		return nil
	default:
		writeCanonicalString(dst, redactedValue)
		return nil
	}
}

func encodeSecretReferenceContainer(dst *bytes.Buffer, value any) error {
	switch typed := value.(type) {
	case map[string]any:
		if len(typed) == 0 {
			dst.WriteString("{}")
			return nil
		}
		var stackKeys [16]string
		keys := sortedMapKeys(typed, stackKeys[:])
		dst.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				dst.WriteByte(',')
			}
			writeCanonicalString(dst, k)
			dst.WriteByte(':')
			if err := encodeSecretValue(dst, typed[k]); err != nil {
				return err
			}
		}
		dst.WriteByte('}')
		return nil
	case []any:
		dst.WriteByte('[')
		for i, child := range typed {
			if i > 0 {
				dst.WriteByte(',')
			}
			if err := encodeSecretValue(dst, child); err != nil {
				return err
			}
		}
		dst.WriteByte(']')
		return nil
	default:
		return encodeSecretValue(dst, value)
	}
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

// Fleet lifecycle membership is a derived projection of the canonical nodes
// list. Both fields retain set semantics, but their positional relationship is
// part of the closed CUE contract: member N describes node N. Restore that
// relationship after the independent set normalizers have sorted both lists.
func alignFleetLifecycleMembership(value map[string]any) {
	nodes, ok := value["nodes"].([]any)
	if !ok || len(nodes) == 0 {
		return
	}
	lifecycle, ok := value["fleetLifecycle"].(map[string]any)
	if !ok {
		return
	}
	membership, ok := lifecycle["membership"].(map[string]any)
	if !ok {
		return
	}
	members, ok := membership["members"].([]any)
	if !ok || len(members) != len(nodes) {
		return
	}

	membersByNodeRef := make(map[string]any, len(members))
	for _, rawMember := range members {
		member, ok := rawMember.(map[string]any)
		if !ok {
			return
		}
		nodeRef, ok := member["nodeRef"].(string)
		if !ok || nodeRef == "" {
			return
		}
		if _, duplicate := membersByNodeRef[nodeRef]; duplicate {
			return
		}
		membersByNodeRef[nodeRef] = rawMember
	}

	aligned := make([]any, len(nodes))
	for index, rawNode := range nodes {
		node, ok := rawNode.(map[string]any)
		if !ok {
			return
		}
		nodeID, ok := node["id"].(string)
		if !ok || nodeID == "" {
			return
		}
		member, exists := membersByNodeRef[nodeID]
		if !exists {
			return
		}
		aligned[index] = member
	}
	membership["members"] = aligned
}

type secretKeyClass uint8

const (
	keyClassNormal secretKeyClass = iota
	keyClassSecretRefContainer
	keyClassSecretDeclaration
	keyClassNonSecretPolicyMetadata
	keyClassSecretValue
)

func classifySecretKey(key string) secretKeyClass {
	if key == "" {
		return keyClassNormal
	}
	compact := compactKey(key)
	switch compact {
	case "secretrefs", "credentialrefs":
		return keyClassSecretRefContainer
	case "secretinputs", "secretinputrefs", "secretinputbindings", "secretenvironment", "companionsecretenvironment", "secretfiles":
		return keyClassSecretDeclaration
	case "requireresolvedsecrets", "requiresresolvedsecrets", "credentialttlseconds", "cloudmayissuedevicecredentials", "implicitsecretsharing":
		return keyClassNonSecretPolicyMetadata
	case "apikey", "privatekey", "credential", "credentials", "credentialref", "credentialsref":
		return keyClassSecretValue
	}
	if strings.Contains(compact, "secret") || strings.Contains(compact, "password") ||
		strings.Contains(compact, "passphrase") || strings.Contains(compact, "token") {
		return keyClassSecretValue
	}
	return keyClassNormal
}

func compactKey(key string) string {
	needsWork := false
	hasNonASCII := false
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c >= 0x80 {
			hasNonASCII = true
			break
		}
		if (c >= 'A' && c <= 'Z') || c == '_' || c == '-' {
			needsWork = true
		}
	}
	if hasNonASCII {
		return compactKeyReplacer.Replace(strings.ToLower(key))
	}
	if !needsWork {
		return key
	}
	var stackBuf [64]byte
	var buf []byte
	if len(key) <= len(stackBuf) {
		buf = stackBuf[:0]
	} else {
		buf = make([]byte, 0, len(key))
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c == '_' || c == '-' {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf = append(buf, c)
	}
	return string(buf)
}

func normalizeSecretValue(value any) (any, error) {
	switch typed := value.(type) {
	case string:
		if isSecretRef(typed) || typed == "{{clientSecret}}" {
			return typed, nil
		}
		return redactedValue, nil
	case []any:
		result := make([]any, len(typed))
		for i, child := range typed {
			normalized, err := normalizeSecretValue(child)
			if err != nil {
				return nil, err
			}
			result[i] = normalized
		}
		return result, nil
	case nil:
		return nil, nil
	default:
		// Objects and non-string scalar credentials cannot be safe references.
		return redactedValue, nil
	}
}

func normalizeSecretReferenceContainer(value any) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, child := range typed {
			normalized, err := normalizeSecretValue(child)
			if err != nil {
				return nil, err
			}
			result[key] = normalized
		}
		return result, nil
	case []any:
		result := make([]any, len(typed))
		for i, child := range typed {
			normalized, err := normalizeSecretValue(child)
			if err != nil {
				return nil, err
			}
			result[i] = normalized
		}
		return result, nil
	default:
		return normalizeSecretValue(value)
	}
}

type secretPathSeg struct {
	key   string
	index int // >= 0 when slice element, -1 when map key
}

func formatSecretPath(rootPath string, segs []secretPathSeg) string {
	if len(segs) == 0 {
		return rootPath
	}
	var b strings.Builder
	b.Grow(len(rootPath) + len(segs)*16)
	b.WriteString(rootPath)
	for _, seg := range segs {
		if seg.index >= 0 {
			b.WriteByte('[')
			b.WriteString(strconv.Itoa(seg.index))
			b.WriteByte(']')
		} else {
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(seg.key)
		}
	}
	return b.String()
}

func validateSecretReferences(value any, path, key string) error {
	var stack [16]secretPathSeg
	return validateSecretReferencesSegs(value, path, stack[:0], key)
}

func validateSecretReferencesSegs(value any, rootPath string, segs []secretPathSeg, key string) error {
	switch classifySecretKey(key) {
	case keyClassSecretDeclaration, keyClassNonSecretPolicyMetadata:
		return nil
	case keyClassSecretRefContainer:
		return validateSecretReferenceContainerSegs(value, rootPath, segs)
	case keyClassSecretValue:
		// This exact deferred token is declaration metadata only inside the
		// governed Pocket ID environment. Material is substituted after custody
		// resolution at runtime; arbitrary literals and other paths stay closed.
		if s, ok := value.(string); ok && s == "{{clientSecret}}" && strings.HasSuffix(formatSecretPath(rootPath, segs), ".pocketIDClient.environment."+key) {
			return nil
		}
		return validateSecretReferenceValueSegs(value, rootPath, segs)
	}
	switch typed := value.(type) {
	case nil, bool, string, json.Number, float64, float32,
		int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return nil
	case map[string]any:
		for childKey, child := range typed {
			if err := validateSecretReferencesSegs(child, rootPath, append(segs, secretPathSeg{key: childKey, index: -1}), childKey); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range typed {
			if err := validateSecretReferencesSegs(child, rootPath, append(segs, secretPathSeg{index: i}), key); err != nil {
				return err
			}
		}
	default:
		if namedMap, ok := unwrapNamedMap(value); ok {
			if namedMap == nil {
				return nil
			}
			if isGenericJSONValue(namedMap) {
				return validateSecretReferencesSegs(namedMap, rootPath, segs, key)
			}
		}
		// CUE-exported aliases are normalized before reaching nested values.
		normalized, err := normalizeJSON(value, false, "")
		if err != nil {
			return err
		}
		if normalizedMap, ok := normalized.(map[string]any); ok {
			return validateSecretReferencesSegs(normalizedMap, rootPath, segs, key)
		}
	}
	return nil
}

func validateSecretReferenceContainerSegs(value any, rootPath string, segs []secretPathSeg) error {
	switch typed := value.(type) {
	case map[string]any:
		for name, reference := range typed {
			if err := validateSecretReferenceValueSegs(reference, rootPath, append(segs, secretPathSeg{key: name, index: -1})); err != nil {
				return err
			}
		}
		return nil
	case []any:
		for i, reference := range typed {
			if err := validateSecretReferenceValueSegs(reference, rootPath, append(segs, secretPathSeg{index: i})); err != nil {
				return err
			}
		}
		return nil
	default:
		return validateSecretReferenceValueSegs(value, rootPath, segs)
	}
}

func validateSecretReferenceValueSegs(value any, rootPath string, segs []secretPathSeg) error {
	switch typed := value.(type) {
	case string:
		if isSecretRef(typed) {
			return nil
		}
	case []any:
		for i, child := range typed {
			if err := validateSecretReferenceValueSegs(child, rootPath, append(segs, secretPathSeg{index: i})); err != nil {
				return err
			}
		}
		return nil
	}
	return fail(ErrUnsafeSecretReference, formatSecretPath(rootPath, segs), "plaintext or embedded secret material is forbidden; use a secret://, vault://, doppler://, or homelab:// reference")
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
