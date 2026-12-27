package resolvedplan

import (
	"bytes"
	"slices"
)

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
