package coolify

import (
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

func parseComposeMappingNode(raw []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, errors.New("compose document is empty")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("compose document root must be a YAML mapping")
	}
	return cloneYAMLNode(root), nil
}

func cloneYAMLNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, c := range n.Content {
			cp.Content[i] = cloneYAMLNode(c)
		}
	}
	return &cp
}

func isResetOrOverrideNode(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	return n.Tag == "!reset" || n.Tag == "!override"
}

func clearComposeResetTag(n *yaml.Node) *yaml.Node {
	cp := cloneYAMLNode(n)
	if cp.Tag == "!reset" || cp.Tag == "!override" {
		cp.Tag = ""
	}
	return cp
}

func mappingGet(m *yaml.Node, key string) (*yaml.Node, int) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1], i
		}
	}
	return nil, -1
}

func mappingSet(m *yaml.Node, key string, val *yaml.Node) {
	if _, idx := mappingGet(m, key); idx >= 0 {
		m.Content[idx+1] = val
		return
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
}

func mergeGenericMapping(base, overlay *yaml.Node) *yaml.Node {
	merged := cloneYAMLNode(base)
	for i := 0; i+1 < len(overlay.Content); i += 2 {
		mappingSet(merged, overlay.Content[i].Value, clearComposeResetTag(overlay.Content[i+1]))
	}
	return merged
}

func mergeAdditiveSequence(base, overlay *yaml.Node) *yaml.Node {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	appendNodeItems := func(n *yaml.Node) {
		if n == nil || n.Tag == "!!null" {
			return
		}
		if n.Kind == yaml.SequenceNode {
			for _, item := range n.Content {
				seq.Content = append(seq.Content, cloneYAMLNode(item))
			}
			return
		}
		seq.Content = append(seq.Content, cloneYAMLNode(n))
	}
	appendNodeItems(base)
	appendNodeItems(overlay)
	return seq
}

func mergeKeyValueNodes(service, field string, base, overlay *yaml.Node) (*yaml.Node, error) {
	orderedKeys := make([]string, 0)
	kv := make(map[string]*yaml.Node)
	ingest := func(n *yaml.Node) error {
		if n == nil || n.Tag == "!!null" {
			return nil
		}
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i].Value
				if _, exists := kv[k]; !exists {
					orderedKeys = append(orderedKeys, k)
				}
				kv[k] = cloneYAMLNode(n.Content[i+1])
			}
		case yaml.SequenceNode:
			for _, item := range n.Content {
				if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
					return fmt.Errorf("coolify proxy guard: service %q %s: non-string entry is not allowed", service, field)
				}
				k, v, hasEq := strings.Cut(item.Value, "=")
				k = strings.TrimSpace(k)
				if k == "" {
					continue
				}
				if _, exists := kv[k]; !exists {
					orderedKeys = append(orderedKeys, k)
				}
				if hasEq {
					kv[k] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
				} else {
					kv[k] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: ""}
				}
			}
		default:
			return fmt.Errorf("coolify proxy guard: service %q %s: unsupported value", service, field)
		}
		return nil
	}
	if err := ingest(base); err != nil {
		return nil, err
	}
	if err := ingest(overlay); err != nil {
		return nil, err
	}

	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, k := range orderedKeys {
		out.Content = append(out.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k},
			kv[k],
		)
	}
	return out, nil
}
