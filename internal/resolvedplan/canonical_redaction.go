package resolvedplan

import (
	"encoding/json"
	"strconv"
	"strings"
)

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
