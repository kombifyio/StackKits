package denial

import (
	"encoding/json"
	"math"
	"regexp"
	"time"
	"unicode/utf8"
)

type Cause string

const (
	CauseAuthentication       Cause = "authentication"
	CauseAuthorization        Cause = "authorization"
	CauseModelPolicy          Cause = "model_policy"
	CauseFunding              Cause = "funding"
	CauseCapacity             Cause = "capacity"
	CauseConfiguration        Cause = "configuration"
	CauseInfrastructure       Cause = "infrastructure"
	CauseProvider             Cause = "provider"
	CapabilityModelExecutions       = "ai.model-executions"
	CapabilityAgentRuns             = "ai.agent-runs"
)

type ActionKind string

const (
	ActionRetry             ActionKind = "retry"
	ActionSignIn            ActionKind = "sign_in"
	ActionSelectModel       ActionKind = "select_model"
	ActionSelectFreeModel   ActionKind = "select_free_model"
	ActionConfigureProvider ActionKind = "configure_provider"
	ActionUseProviderKey    ActionKind = "use_provider_key"
	ActionUseModelEndpoint  ActionKind = "use_model_endpoint"
	ActionManagePlan        ActionKind = "manage_plan"
	ActionContactSupport    ActionKind = "contact_support"
)

// Action is semantic: clients map it to their own trusted UI, never a served
// executable or arbitrary navigation URL. Validate checks the kind's parameters.
type Action struct {
	Kind       ActionKind `json:"kind"`
	ModelID    string     `json:"model_id,omitempty"`
	ProviderID string     `json:"provider_id,omitempty"`
	EndpointID string     `json:"endpoint_id,omitempty"`
}

type Localization struct {
	TitleMessageID     string         `json:"title_message_id"`
	BodyMessageID      string         `json:"body_message_id"`
	NextStepMessageIDs []string       `json:"next_step_message_ids"`
	MessageParams      map[string]any `json:"message_params,omitempty"`
}

var (
	timestampPattern  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$`)
	codePattern       = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
	messagePattern    = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)+$`)
	paramPattern      = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]*$`)
	capabilityPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)
	featurePattern    = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)
)

func bounded(value string, max int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) > 0 && utf8.RuneCountInString(value) <= max
}

func (a Action) Validate() error {
	model, provider, endpoint, complete := a.parameters()
	if !complete {
		return ErrInvalidEnvelope
	}
	if (!model && a.ModelID != "") || (!provider && a.ProviderID != "") || (!endpoint && a.EndpointID != "") {
		return ErrInvalidEnvelope
	}
	for _, value := range []string{a.ModelID, a.ProviderID, a.EndpointID} {
		if value != "" && !bounded(value, 256) {
			return ErrInvalidEnvelope
		}
	}
	return nil
}

// parameters reports which identifiers the action's kind accepts, and whether
// the kind is known and carries the identifier it requires.
func (a Action) parameters() (model, provider, endpoint, complete bool) {
	switch a.Kind {
	case ActionSelectModel:
		return true, false, false, a.ModelID != ""
	case ActionSelectFreeModel:
		return true, false, false, true // Empty opens a picker restricted to free models.
	case ActionConfigureProvider:
		return false, true, false, true
	case ActionUseProviderKey:
		return false, true, false, a.ProviderID != ""
	case ActionUseModelEndpoint:
		return false, false, true, a.EndpointID != ""
	case ActionRetry, ActionSignIn, ActionManagePlan, ActionContactSupport:
		return false, false, false, true
	default:
		return false, false, false, false
	}
}

func (l *Localization) validate(steps int) error {
	if l == nil {
		return nil
	}
	if !messageIDOK(l.TitleMessageID) || !messageIDOK(l.BodyMessageID) || len(l.NextStepMessageIDs) != steps || len(l.MessageParams) > 32 {
		return ErrGuidanceObject
	}
	for _, id := range l.NextStepMessageIDs {
		if !messageIDOK(id) {
			return ErrGuidanceObject
		}
	}
	for key, value := range l.MessageParams {
		if !paramPattern.MatchString(key) || !messageParamOK(value) {
			return ErrGuidanceObject
		}
	}
	return nil
}

func messageIDOK(id string) bool {
	return bounded(id, 160) && messagePattern.MatchString(id)
}

// messageParamOK admits bounded text, booleans and finite numbers.
func messageParamOK(value any) bool {
	switch v := value.(type) {
	case string:
		return utf8.ValidString(v) && utf8.RuneCountInString(v) <= 512
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case float64:
		return finite(v)
	case float32:
		return finite(float64(v))
	case json.Number:
		number, err := v.Float64()
		return err == nil && finite(number)
	default:
		return false
	}
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func (e Envelope) modelFailure() bool {
	return e.Capability == CapabilityModelExecutions || e.Capability == CapabilityAgentRuns
}

func (e Envelope) validateExtensions() error {
	if !e.optionalFieldsOK() || !featuresOK(e.RequiredFeatures) || !featuresOK(e.MissingFeatures) || len(e.Actions) > 16 {
		return ErrInvalidEnvelope
	}
	for _, action := range e.Actions {
		if err := action.Validate(); err != nil {
			return err
		}
	}
	if err := e.UserGuidance.Localization.validate(len(e.UserGuidance.NextSteps)); err != nil {
		return err
	}
	if !e.modelFailure() {
		return nil
	}
	return e.validateModelFailure()
}

func (e Envelope) optionalFieldsOK() bool {
	return knownCause(e.Cause) &&
		optionalBounded(e.RequestID, 256) &&
		optionalBounded(e.ProviderID, 256) &&
		(e.Capability == "" || capabilityPattern.MatchString(e.Capability)) &&
		(e.RetryAfterMS == nil || (*e.RetryAfterMS >= 0 && *e.RetryAfterMS <= 9007199254740991)) &&
		e.validReset() &&
		optionalBounded(e.Remediation, 2000)
}

// knownCause admits an absent cause or one of the declared causes.
func knownCause(cause Cause) bool {
	switch cause {
	case "", CauseAuthentication, CauseAuthorization, CauseModelPolicy, CauseFunding, CauseCapacity, CauseConfiguration, CauseInfrastructure, CauseProvider:
		return true
	default:
		return false
	}
}

func optionalBounded(value string, limit int) bool {
	return value == "" || bounded(value, limit)
}

// featuresOK admits well-formed feature names without duplicates.
func featuresOK(features []string) bool {
	seen := map[string]bool{}
	for _, feature := range features {
		if !featurePattern.MatchString(feature) || seen[feature] {
			return false
		}
		seen[feature] = true
	}
	return true
}

// validateModelFailure requires the classification every model or agent-run
// failure carries.
func (e Envelope) validateModelFailure() error {
	if e.Cause == "" || e.RequestID == "" || e.Actions == nil || e.UserGuidance.Localization == nil || e.SupportContext == nil {
		return ErrInvalidEnvelope
	}
	for key, value := range e.SupportContext {
		if !supportEntryOK(key, value) {
			return ErrInvalidEnvelope
		}
	}
	if _, ok := e.SupportContext["stage"]; !ok {
		return ErrInvalidEnvelope
	}
	return nil
}

func supportEntryOK(key string, value any) bool {
	limit := 256
	switch key {
	case "origin", "profile_binding", "product", "workload", "policy_binding", "catalog_binding", "model_id", "agent_id", "provider_id":
	case "route_template":
		limit = 512
	case "stage":
		if !knownStage(value) {
			return false
		}
	default:
		return false
	}
	text, ok := value.(string)
	return ok && bounded(text, limit)
}

func knownStage(value any) bool {
	switch value {
	case "facts", "selection", "reservation", "provider", "settlement", "transport", "authentication", "authorization":
		return true
	default:
		return false
	}
}

func (e Envelope) validReset() bool {
	if e.ResetAt == "" {
		return true
	}
	_, err := time.Parse(time.RFC3339Nano, e.ResetAt)
	return err == nil && timestampPattern.MatchString(e.ResetAt)
}
