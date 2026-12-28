package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/homegraph"
)

func homeGraphVoiceFile(graph homegraph.Graph) string {
	return homeGraphMappingDir + "/voice-" + graph.SpaceID + ".json"
}

func encodeHomeGraphVoice(graph homegraph.Graph) ([]byte, error) {
	data, err := json.Marshal(graph)
	if err != nil || len(data) > homegraph.MaxSyncDocumentBytes {
		return nil, errors.New("home graph voice document exceeds the sync limit")
	}
	return data, nil
}

// admitHomeGraphVoice refuses an older revision than the published one and
// changed content at the same revision except a loss of HA playback links.
func admitHomeGraphVoice(tx *confinedfs.Transaction, graph homegraph.Graph, data []byte) error {
	target := homeGraphVoiceFile(graph)
	exists, _, err := tx.Exists(target)
	if err != nil || !exists {
		return err
	}
	previous, _, err := tx.ReadStableBounded(target, homegraph.MaxSyncDocumentBytes)
	if err != nil {
		return err
	}
	var prior homegraph.Graph
	if json.Unmarshal(previous, &prior) != nil || prior.SpaceID != graph.SpaceID || graph.Revision < prior.Revision ||
		(graph.Revision == prior.Revision && !bytes.Equal(data, previous) && !prior.DropsOnlyVoiceLinks(graph, data)) {
		return errors.New("home graph voice revision rollback or conflict")
	}
	return nil
}

// checkHomeGraphVoice reports whether graph may replace the published voice
// document. It writes nothing, so a refused run never refreshes that document.
func checkHomeGraphVoice(workspace string, graph homegraph.Graph) error {
	data, err := encodeHomeGraphVoice(graph)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	return admitHomeGraphVoice(tx, graph, data)
}

// saveHomeGraphVoice publishes Cloud's approved graph to a local read-only
// SpeechKit consumer. It contains references and roles, never HA credentials.
// Call it only for a run whose Home Assistant installation is proven.
func saveHomeGraphVoice(workspace string, graph homegraph.Graph) error {
	data, err := encodeHomeGraphVoice(graph)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	if err := tx.MkdirAll(homeGraphMappingDir, 0o700); err != nil {
		return err
	}
	if err := admitHomeGraphVoice(tx, graph, data); err != nil {
		return err
	}
	return replaceHomeGraphVoice(tx, graph, data)
}

// withdrawHomeGraphVoice runs under the connector's output lock after a
// confirmed adoption. Empty the previous grants but keep the revision fence.
// Neither the old household nor a pending Cloud commit may keep playing
// through the same installation until a newer graph is accepted.
func withdrawHomeGraphVoice(workspace, space string) error {
	if space == "" {
		return nil
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	target := homeGraphVoiceFile(homegraph.Graph{SpaceID: space})
	exists, _, err := tx.Exists(target)
	if err != nil || !exists {
		return err
	}
	raw, _, err := tx.ReadStableBounded(target, homegraph.MaxSyncDocumentBytes)
	if err != nil {
		return err
	}
	var prior homegraph.Graph
	if json.Unmarshal(raw, &prior) != nil || prior.SpaceID != space {
		return errors.New("home graph voice snapshot cannot be withdrawn")
	}
	empty := homegraph.Graph{
		Schema: homegraph.SchemaID, SpaceID: space, Revision: prior.Revision,
		LeadingSystem: prior.LeadingSystem, MirrorClasses: []string{},
		Floors: []homegraph.Floor{}, Rooms: []homegraph.Room{},
		Devices: []homegraph.Device{}, Assignments: []homegraph.Assignment{},
	}
	if err := empty.Validate(); err != nil {
		return err
	}
	data, err := encodeHomeGraphVoice(empty)
	if err != nil || bytes.Equal(data, raw) {
		return err
	}
	return replaceHomeGraphVoice(tx, empty, data)
}

func replaceHomeGraphVoice(tx *confinedfs.Transaction, graph homegraph.Graph, data []byte) error {
	staged := fmt.Sprintf("%s/.voice-%d.tmp", homeGraphMappingDir, os.Getpid())
	if exists, info, _ := tx.Exists(staged); exists {
		_ = tx.RemoveRegularFile(staged, info)
	}
	if err := tx.WriteFileExclusive(staged, data, 0o600); err != nil {
		return err
	}
	defer func() {
		if exists, info, _ := tx.Exists(staged); exists {
			_ = tx.RemoveRegularFile(staged, info)
		}
	}()
	_, err := tx.ReplaceRegularFile(staged, homeGraphVoiceFile(graph))
	return err
}
