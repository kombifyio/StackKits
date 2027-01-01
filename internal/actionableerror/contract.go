// Package actionableerror owns the stable CLI/MCP recovery guidance envelope.
package actionableerror

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const SchemaVersionV1 = "stackkit.actionable-error/v1"
const MaxAccessPolicyRefs = 8

var accessPolicyRefPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func IsAccessPolicyRef(ref string) bool { return accessPolicyRefPattern.MatchString(ref) }

type Contract struct {
	SchemaVersion    string   `json:"schemaVersion"`
	Code             string   `json:"code"`
	ReasonCode       string   `json:"reasonCode"`
	Message          string   `json:"message"`
	UserGuidance     []string `json:"userGuidance"`
	Retryable        bool     `json:"retryable"`
	AccessPolicyRefs []string `json:"accessPolicyRefs,omitempty"`
	// RetryAfter is the RFC 3339 UTC time an external authority named for the
	// next attempt; it is omitted when no authority named one.
	RetryAfter string `json:"retryAfter,omitempty"`
	// PlanHash names the saved plan a refusal is about, so the next command can
	// be bound to exactly that one.
	PlanHash string `json:"planHash,omitempty"`
}

func New(code, reason, message string, guidance []string, retryable bool) Contract {
	clean := make([]string, 0, len(guidance))
	for _, item := range guidance {
		if item = strings.TrimSpace(item); item != "" {
			clean = append(clean, item)
		}
	}
	return Contract{
		SchemaVersion: SchemaVersionV1,
		Code:          strings.TrimSpace(code), ReasonCode: strings.TrimSpace(reason), Message: strings.TrimSpace(message),
		UserGuidance: clean, Retryable: retryable,
	}
}

func (c Contract) Validate() error {
	if c.SchemaVersion != SchemaVersionV1 {
		return fmt.Errorf("actionable error schemaVersion must be %q", SchemaVersionV1)
	}
	for field, value := range map[string]string{"code": c.Code, "reasonCode": c.ReasonCode, "message": c.Message} {
		if strings.TrimSpace(value) == "" || value != strings.TrimSpace(value) || strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("actionable error %s is required and canonical", field)
		}
	}
	if len(c.UserGuidance) == 0 {
		return errors.New("actionable error requires at least one recovery action")
	}
	if len(c.AccessPolicyRefs) > MaxAccessPolicyRefs {
		return errors.New("actionable error has too many access policy references")
	}
	for _, ref := range c.AccessPolicyRefs {
		if !IsAccessPolicyRef(ref) {
			return errors.New("actionable error has an invalid access policy reference")
		}
	}
	if c.RetryAfter != "" {
		parsed, err := time.Parse(time.RFC3339, c.RetryAfter)
		if err != nil || parsed.Location() != time.UTC || parsed.Format(time.RFC3339) != c.RetryAfter {
			return errors.New("actionable error retryAfter must be a canonical RFC 3339 UTC time")
		}
		if !c.Retryable {
			return errors.New("actionable error retryAfter requires a retryable condition")
		}
	}
	for index, guidance := range c.UserGuidance {
		if strings.TrimSpace(guidance) == "" || guidance != strings.TrimSpace(guidance) || strings.ContainsRune(guidance, '\x00') {
			return fmt.Errorf("actionable error userGuidance[%d] is not canonical", index)
		}
	}
	return nil
}
