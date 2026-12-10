package appsetup

import (
	"encoding/json"
	"runtime"
	"time"

	"github.com/kombifyio/stackkits/internal/hostcustody"
)

// The handover of the active connector credential to its local consumer.
//
// The connector credential is issued for the kombify host connector
// (kombify-connect, AI Platform `services/agents/agents/integrations/
// kombify-connect`) that runs on this same node and relays the household's
// Home Assistant to kombify: the native MCP relay, smart-home state and
// commands, media, and the dashboard camera picture it serves on the home
// network. The credential is born here, in encrypted node custody, so it
// needs no Wallet host delivery (that path brings a secret from the Wallet to
// a node); it never leaves the node. The node hands the current generation to
// the consumer in one private file (hostcustody.HandOverToLocalConsumer):
//
//	/var/lib/stackkit/handover/kombify-connect/home-assistant.json   (0600, directory 0700)
//	{"schema":"stackkit.home-assistant-connector-handover/v1","ref":"secret:local/home-assistant-connector/<id>",
//	 "origin":"http://127.0.0.1:<port>","token":"<credential>","expiresAt":"<RFC 3339>"}
//
// It is written when the first credential is active, replaced after every
// rotation before the retired token is deleted, written again whenever the
// active credential is opened or ensured (`setup connector --verify-only`,
// the periodic rotation driver, and the home graph commands), so a removed
// file or a lost one is repaired, and removed when the connector is revoked
// (only while it holds that connector's credential). The handover is best
// effort: a node that cannot write it (not root, not Linux) keeps its custody
// and receipts unchanged, and the consumer keeps its owner-written file. No
// receipt, log, command or result carries the token; the signed receipts do
// not mention the handover.
const homeAssistantConnectorHandoverSchema = "stackkit.home-assistant-connector-handover/v1"

// homeAssistantConnectorHandoverFile is the fixed path kombify-connect reads
// by default (Linux only).
const homeAssistantConnectorHandoverFile = "/var/lib/stackkit/handover/kombify-connect/home-assistant.json"

type homeAssistantConnectorHandover struct {
	Schema    string    `json:"schema"`
	Ref       string    `json:"ref"`
	Origin    string    `json:"origin"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func homeAssistantConnectorHandoverPath() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	return homeAssistantConnectorHandoverFile
}

// handOver writes the active generation for the local consumer.
func (s *haConnectorSession) handOver() {
	path := homeAssistantConnectorHandoverPath()
	if path == "" || s.record.State != "active" || s.record.Token == "" || !time.Now().Before(s.record.ExpiresAt) {
		return
	}
	raw, err := json.Marshal(homeAssistantConnectorHandover{
		Schema: homeAssistantConnectorHandoverSchema, Ref: s.ref, Origin: s.record.Origin, Token: s.record.Token, ExpiresAt: s.record.ExpiresAt.UTC(),
	})
	if err != nil {
		return
	}
	defer clear(raw)
	_ = hostcustody.HandOverToLocalConsumer(path, raw)
}

// withdrawHandover removes the handover while it holds this connector's
// credential; another connector's handover stays.
func (s *haConnectorSession) withdrawHandover() {
	_ = hostcustody.WithdrawFromLocalConsumer(homeAssistantConnectorHandoverPath(), func(current []byte) bool {
		var handover homeAssistantConnectorHandover
		return json.Unmarshal(current, &handover) != nil || handover.Ref == s.ref
	})
}
