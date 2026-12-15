package appsetup

import (
	"encoding/json"
	"errors"
	"runtime"
	"time"

	"github.com/kombifyio/stackkits/internal/hostcustody"
)

// The local Linux consumer reopens this private file for each use. It
// checks the Guard and live container before using the enclosed generation.
// Encrypted issuer custody survives a delivery failure. The signed evidence
// records whether this exact generation reached the protected path, so the
// service cannot claim a usable connection from issuance alone.
const homeAssistantConnectorHandoverSchema = "stackkit.home-assistant-connector-handover/v1"

// homeAssistantConnectorHandoverFile is the fixed path kombify-connect reads
// by default (Linux only).
const homeAssistantConnectorHandoverFile = "/var/lib/stackkit/handover/kombify-connect/home-assistant.json"

type homeAssistantConnectorHandover struct {
	ContainerID         string    `json:"containerId"`
	ContainerGeneration string    `json:"containerGeneration"`
	GuardIdentity       string    `json:"guardIdentity"`
	Schema              string    `json:"schema"`
	Ref                 string    `json:"ref"`
	Origin              string    `json:"origin"`
	Token               string    `json:"token"`
	ExpiresAt           time.Time `json:"expiresAt"`
}

func homeAssistantConnectorHandoverPath() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	return homeAssistantConnectorHandoverFile
}

// The signed receipt addresses a stable custody slot. The consumer sees
// the enrollment inside that slot, not the storage address or token ID.
func (s *haConnectorSession) handoverRef() string {
	if s.record.Enrollment == "" {
		// Existing records keep their original handover until revoked.
		return s.ref
	}
	return HomeAssistantConnectorRefPrefix + s.record.Enrollment
}

// handOver writes the active generation for the local consumer.
func (s *haConnectorSession) handOver() {
	path := s.handoverPath
	if path == "" || s.record.State != "active" || s.record.Token == "" || !time.Now().Before(s.record.ExpiresAt) {
		return
	}
	raw, err := s.handoverDocument()
	if err != nil {
		return
	}
	defer clear(raw)
	_ = hostcustody.HandOverToLocalConsumer(path, raw)
}

func (s *haConnectorSession) handoverDocument() ([]byte, error) {
	id := s.record.Binding.ContainerID
	generation := homeContainerGeneration(s.hostRoot, id)
	if generation == "" {
		return nil, errors.New("home_assistant_connector_runtime_unverified")
	}
	return json.Marshal(homeAssistantConnectorHandover{
		ContainerID: id, ContainerGeneration: generation,
		GuardIdentity: s.record.Guard,
		Schema:        homeAssistantConnectorHandoverSchema, Ref: s.handoverRef(), Origin: s.record.Origin, Token: s.record.Token, ExpiresAt: s.record.ExpiresAt.UTC(),
	})
}

// A signed active credential can exist without a usable local file.
func (s *haConnectorSession) handoverCurrent() bool {
	if s.record.State != "active" || s.record.Guard == "" || s.record.Guard != s.guard || !time.Now().Before(s.record.ExpiresAt) {
		return false
	}
	raw, err := s.handoverDocument()
	defer clear(raw)
	return err == nil && hostcustody.LocalConsumerHas(s.handoverPath, raw)
}

// withdrawHandover removes the handover while it holds this connector's
// credential; another connector's handover stays.
func (s *haConnectorSession) withdrawHandover() {
	_ = hostcustody.WithdrawFromLocalConsumer(s.handoverPath, func(current []byte) bool {
		var handover homeAssistantConnectorHandover
		return json.Unmarshal(current, &handover) != nil || handover.Ref == s.handoverRef()
	})
}
