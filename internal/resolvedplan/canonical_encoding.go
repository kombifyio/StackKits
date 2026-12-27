package resolvedplan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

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
