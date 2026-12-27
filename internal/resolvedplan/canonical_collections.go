package resolvedplan

import (
	"bytes"
	"slices"
)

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
