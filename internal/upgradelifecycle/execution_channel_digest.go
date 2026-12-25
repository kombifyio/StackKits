package upgradelifecycle

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"

	"gopkg.in/yaml.v3"
)

// executionChannelIdentityFields name one execution channel. A digest moves
// between two Inventory documents only where all of them are equal.
var executionChannelIdentityFields = []string{"apiVersion", "kind", "channelRef", "siteRef", "nodeRef", "operationClass"}

var executionChannelDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// CopyExecutionChannelDigests copies operationsProcess.executableSha256 from
// the channels of one Inventory document into the same channels of another and
// reports whether that changed anything. The operations executable belongs to
// the node agent, which replaces it with every one of its own updates; the rest
// of a channel is the owner's topology. A channel with another key, contract,
// Site, node or executable path keeps its digest, and so does one whose path is
// not absolute and clean or whose digest is not a canonical SHA-256 on both
// sides, so whoever compares or binds it afterwards still refuses the
// difference.
func CopyExecutionChannelDigests(into, from map[string]any) bool {
	changed := false
	for channelRef, raw := range into {
		channel, _ := raw.(map[string]any)
		source, _ := from[channelRef].(map[string]any)
		if channel == nil || source == nil {
			continue
		}
		same := true
		for _, field := range executionChannelIdentityFields {
			value, _ := channel[field].(string)
			same = same && value != "" && source[field] == value
		}
		process, _ := channel["operationsProcess"].(map[string]any)
		sourceProcess, _ := source["operationsProcess"].(map[string]any)
		executable, _ := process["executable"].(string)
		if !same || !path.IsAbs(executable) || path.Clean(executable) != executable || sourceProcess["executable"] != executable {
			continue
		}
		digest, _ := process["executableSha256"].(string)
		sourceDigest, _ := sourceProcess["executableSha256"].(string)
		if !executionChannelDigestPattern.MatchString(digest) || !executionChannelDigestPattern.MatchString(sourceDigest) || digest == sourceDigest {
			continue
		}
		process["executableSha256"] = sourceDigest
		changed = true
	}
	return changed
}

// ProjectExecutionChannelDigests returns an earlier Inventory document, such as
// the one a plan or a checkpoint sealed, with the operations executable digests
// of the current one (see CopyExecutionChannelDigests). Without a difference it
// returns the earlier document byte for byte. A current one that is missing or
// no Inventory document names no digest: the earlier one then stands or falls by
// its own, which every Apply checks against the executable.
func ProjectExecutionChannelDigests(earlier, current []byte) ([]byte, bool, error) {
	if len(earlier) == 0 || len(current) == 0 {
		return earlier, false, nil
	}
	var document, live map[string]any
	if err := yaml.Unmarshal(earlier, &document); err != nil {
		return nil, false, fmt.Errorf("decode the earlier Inventory: %w", err)
	}
	if yaml.Unmarshal(current, &live) != nil {
		return earlier, false, nil
	}
	channels, _ := document["executionChannels"].(map[string]any)
	liveChannels, _ := live["executionChannels"].(map[string]any)
	if !CopyExecutionChannelDigests(channels, liveChannels) {
		return earlier, false, nil
	}
	projected, err := json.Marshal(document)
	if err != nil {
		return nil, false, fmt.Errorf("encode the projected Inventory: %w", err)
	}
	return projected, true, nil
}
