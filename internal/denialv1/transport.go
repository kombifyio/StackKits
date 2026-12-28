package denial

import (
	"bytes"
	"encoding/json"
	"slices"
)

// errorToken is the wire word both the HTTP alias field and the stream frame
// type use.
const errorToken = "error"

// Parse accepts the canonical envelope and the three running representations
// declared in workspace client-error-transport.v1.schema.json. Aliases are
// validated as their named transport, never admitted as canonical extensions.
func Parse(data []byte) (Envelope, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return Envelope{}, ErrInvalidEnvelope
	}
	if _, stream := fields["denial"]; stream {
		return parseStream(data)
	}
	if raw, http := fields[errorToken]; http {
		aliases := map[string]json.RawMessage{}
		keys := []string{errorToken, "resetAt", "alternatives"}
		if raw = bytes.TrimSpace(raw); len(raw) > 0 && raw[0] == '"' {
			keys = []string{errorToken, "reason", "service", "source", "bucket"}
		}
		for _, key := range keys {
			if value, present := fields[key]; present {
				if isNull(value) {
					return Envelope{}, ErrInvalidEnvelope
				}
				aliases[key] = value
				delete(fields, key)
			}
		}
		wire, err := json.Marshal(aliases)
		if err != nil {
			return Envelope{}, ErrInvalidEnvelope
		}
		canonical, err := json.Marshal(fields)
		if err != nil {
			return Envelope{}, ErrInvalidEnvelope
		}
		envelope, err := parseEnvelope(canonical)
		if err != nil {
			return Envelope{}, err
		}
		if keys[1] == "reason" {
			err = validateGatewayHTTP(wire, envelope)
		} else {
			err = validateAPIHTTP(wire, envelope)
		}
		if err != nil {
			return Envelope{}, err
		}
		return envelope, nil
	}
	return parseEnvelope(data)
}

func onlyFields(fields map[string]json.RawMessage, names ...string) bool {
	for key := range fields {
		found := false
		for _, name := range names {
			if key == name {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func objectFieldsOnly(raw json.RawMessage, names ...string) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields != nil && onlyFields(fields, names...)
}

func decodeTransport(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return ErrInvalidEnvelope
	}
	return nil
}

type apiHTTPAliases struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	ResetAt      *string              `json:"resetAt"`
	Alternatives []apiHTTPAlternative `json:"alternatives"`
}

type apiHTTPAlternative struct {
	Route       string          `json:"route"`
	ProviderIDs json.RawMessage `json:"providerIds"`
	EndpointIDs json.RawMessage `json:"endpointIds"`
}

func validateAPIHTTP(data []byte, envelope Envelope) error {
	if !apiHTTPFieldsOK(data) {
		return ErrInvalidEnvelope
	}
	var aliases apiHTTPAliases
	if decodeTransport(data, &aliases) != nil || !aliases.summaryAgrees(envelope) {
		return ErrInvalidEnvelope
	}
	for _, alternative := range aliases.Alternatives {
		if !alternative.agrees(envelope.Actions) {
			return ErrInvalidEnvelope
		}
	}
	return nil
}

// apiHTTPFieldsOK checks the exact nested field names, which struct decoding
// would match without regard to case.
func apiHTTPFieldsOK(data []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || !objectFieldsOnly(fields[errorToken], "code", "message") {
		return false
	}
	raw, present := fields["alternatives"]
	if !present {
		return true
	}
	var alternatives []map[string]json.RawMessage
	if json.Unmarshal(raw, &alternatives) != nil {
		return false
	}
	for _, alternative := range alternatives {
		if !onlyFields(alternative, "route", "providerIds", "endpointIds") {
			return false
		}
	}
	return true
}

func (a apiHTTPAliases) summaryAgrees(envelope Envelope) bool {
	return codeOK(a.Error.Code) && bounded(a.Error.Message, 2000) && transportResetOK(a.ResetAt) &&
		len(a.Alternatives) <= 2 && a.Error.Code == envelope.ErrorCode && transportResetAgrees(a.ResetAt, envelope)
}

func (a apiHTTPAlternative) agrees(actions []Action) bool {
	switch a.Route {
	case "byok":
		return len(a.EndpointIDs) == 0 && transportIDsOK(a.ProviderIDs) && transportActionsAgree(a.ProviderIDs, actions, ActionUseProviderKey)
	case "endpoint":
		return len(a.ProviderIDs) == 0 && transportIDsOK(a.EndpointIDs) && transportActionsAgree(a.EndpointIDs, actions, ActionUseModelEndpoint)
	default:
		return false
	}
}

func transportActionsAgree(raw json.RawMessage, actions []Action, kind ActionKind) bool {
	if actions == nil {
		return true
	}
	var ids []string
	if json.Unmarshal(raw, &ids) != nil {
		return false
	}
	for _, id := range ids {
		if !slices.ContainsFunc(actions, func(action Action) bool {
			return action.Kind == kind && ((kind == ActionUseProviderKey && action.ProviderID == id) || (kind == ActionUseModelEndpoint && action.EndpointID == id))
		}) {
			return false
		}
	}
	return true
}

func transportIDsOK(raw json.RawMessage) bool {
	var values []string
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 || len(values) > 64 {
		return false
	}
	seen := map[string]bool{}
	for _, value := range values {
		if !bounded(value, 256) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func transportResetOK(reset *string) bool {
	return reset == nil || *reset == "" || (Envelope{ResetAt: *reset}).validReset()
}

func transportResetAgrees(reset *string, envelope Envelope) bool {
	return reset == nil || (!envelope.modelFailure() && envelope.ResetAt == "") || *reset == envelope.ResetAt
}

func validateGatewayHTTP(data []byte, envelope Envelope) error {
	var aliases struct {
		Error   string  `json:"error"`
		Reason  string  `json:"reason"`
		Service string  `json:"service"`
		Source  *string `json:"source"`
		Bucket  *string `json:"bucket"`
	}
	if decodeTransport(data, &aliases) != nil || !bounded(aliases.Error, 256) || !codeOK(aliases.Reason) || !bounded(aliases.Service, 256) || (aliases.Source != nil && *aliases.Source != "gateway_throttle") || (aliases.Bucket != nil && !bounded(*aliases.Bucket, 128)) || aliases.Reason != envelope.ReasonCode {
		return ErrInvalidEnvelope
	}
	return nil
}

type streamFrame struct {
	Type         string          `json:"type"`
	Code         string          `json:"code"`
	Message      string          `json:"message"`
	Status       int             `json:"status"`
	Denial       json.RawMessage `json:"denial"`
	ErrorCode    *string         `json:"errorCode"`
	ReasonCode   *string         `json:"reasonCode"`
	Retryable    *bool           `json:"retryable"`
	ResetAt      *string         `json:"resetAt"`
	UserGuidance *streamGuidance `json:"userGuidance"`
	Param        json.RawMessage `json:"param"`
}

type streamGuidance struct {
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	NextSteps []string `json:"nextSteps"`
}

func parseStream(data []byte) (Envelope, error) {
	var frame streamFrame
	if decodeTransport(data, &frame) != nil || !frame.headerOK() {
		return Envelope{}, ErrInvalidEnvelope
	}
	if err := streamFieldsOK(data); err != nil {
		return Envelope{}, err
	}
	if err := frame.validateAliases(); err != nil {
		return Envelope{}, err
	}
	envelope, err := parseEnvelope(frame.Denial)
	if err != nil {
		return Envelope{}, err
	}
	if !frame.agrees(envelope) {
		return Envelope{}, ErrInvalidEnvelope
	}
	return envelope, nil
}

func (f streamFrame) headerOK() bool {
	return (f.Type == errorToken || f.Type == "RUN_ERROR") && codeOK(f.Code) && bounded(f.Message, 2000) &&
		f.Status >= 400 && f.Status <= 599 && transportResetOK(f.ResetAt)
}

// streamFieldsOK checks exact field names and admits null only for param.
func streamFieldsOK(data []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || !onlyFields(fields, "type", "code", "message", "status", "denial", "errorCode", "reasonCode", "retryable", "resetAt", "userGuidance", "param") {
		return ErrInvalidEnvelope
	}
	if raw, present := fields["userGuidance"]; present && !objectFieldsOnly(raw, "title", "body", "nextSteps") {
		return ErrGuidanceObject
	}
	for key, value := range fields {
		if key != "param" && isNull(value) {
			return ErrInvalidEnvelope
		}
	}
	return nil
}

func (f streamFrame) validateAliases() error {
	for _, code := range []*string{f.ErrorCode, f.ReasonCode} {
		if code != nil && !codeOK(*code) {
			return ErrInvalidEnvelope
		}
	}
	if f.UserGuidance != nil && !f.UserGuidance.bounded() {
		return ErrGuidanceObject
	}
	if len(f.Param) != 0 && !isNull(f.Param) {
		return ErrInvalidEnvelope
	}
	return nil
}

func (g *streamGuidance) bounded() bool {
	if !bounded(g.Title, 160) || !bounded(g.Body, 2000) || len(g.NextSteps) == 0 || len(g.NextSteps) > 8 {
		return false
	}
	for _, step := range g.NextSteps {
		if !bounded(step, 500) {
			return false
		}
	}
	return true
}

// agrees reports whether every alias the frame repeats matches its envelope.
func (f streamFrame) agrees(envelope Envelope) bool {
	guidance := f.UserGuidance
	return f.Code == envelope.ErrorCode && absentOrEqual(f.ErrorCode, envelope.ErrorCode) &&
		absentOrEqual(f.ReasonCode, envelope.ReasonCode) && absentOrEqual(f.Retryable, envelope.Retryable) &&
		transportResetAgrees(f.ResetAt, envelope) &&
		(guidance == nil || (guidance.Title == envelope.UserGuidance.Title && guidance.Body == envelope.UserGuidance.Body && slices.Equal(guidance.NextSteps, envelope.UserGuidance.NextSteps)))
}

func absentOrEqual[T comparable](alias *T, want T) bool {
	return alias == nil || *alias == want
}
