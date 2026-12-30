package identity

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"
)

const (
	// homeResolvedPlanPath is the applied canonical plan of this workspace.
	homeResolvedPlanPath     = "deploy/.stackkit/resolved-plan.json"
	homeResolvedPlanMaxBytes = 32 << 20
	// homeEnrollmentPolicyPath is its identity.deviceEnrollment as Apply
	// recorded it. Every generate replaces the plan's directory, which a
	// running core that mounts it never sees again.
	homeEnrollmentPolicyPath     = ".stackkit/custody/home-verifier/enrollment-policy.json"
	homeEnrollmentPolicyMaxBytes = 64 << 10
)

// ErrHomeEnrollmentUnavailable means the applied plan carries no admissible
// #DeviceEnrollmentPolicy, so this server enrolls nothing.
var ErrHomeEnrollmentUnavailable = errors.New("identity: this server has no applied device enrollment policy")

// HomeEnrollmentPolicy is the runtime form of the applied plan's
// #DeviceEnrollmentPolicy (identity.deviceEnrollment): the per-account device
// cap, the per-account rate limit of enrollment submissions and the admitted
// device key custody classes. Every other field of the contract is fixed and
// checked, never configurable here.
type HomeEnrollmentPolicy struct {
	AuthoritySiteRef     string
	MaxDevicesPerAccount int
	RateLimitAttempts    int
	RateLimitWindow      time.Duration
	CustodyClasses       []string
	// FirstDevice admits the Owner's first device with their passkey alone. It
	// is set exactly for a standalone Cloud home, which has no LAN enrollment
	// listener and so no other way to a first device.
	FirstDevice bool
}

// The two enrollment forms of a home. A home with a LAN lets its enrollment
// listener attest "at home" and admits no first device by passkey alone; a
// standalone Cloud home is always away and admits the Owner's first device
// after a passkey sign-in at the home's own sign-in site.
const (
	homeAttestationLANListener = "authority-lan-listener"
	homeAttestationNone        = "none"
	homeFirstDeviceOwner       = "owner-passkey"
)

// HomeEnrollmentUndoWindow is #HomelabIdentityLifetimesV1.enrollmentUndoSeconds.
const HomeEnrollmentUndoWindow = 24 * time.Hour

// HomeEnrollmentPendingLifetime bounds how long an away enrollment waits for
// its confirmation before it lapses.
const HomeEnrollmentPendingLifetime = 24 * time.Hour

// An Owner of a standalone Cloud home who lost every device comes back with a
// passkey alone after HomeOwnerReturnDelay, within HomeOwnerReturnWindow. The
// times are those of a recovery started from a device (RecoveryDeviceDelay,
// RecoveryRequestWindow).
const (
	HomeOwnerReturnDelay  = RecoveryDeviceDelay
	HomeOwnerReturnWindow = RecoveryRequestWindow
)

type homeDeviceEnrollmentContract struct {
	Mode             string `json:"mode"`
	AuthoritySiteRef string `json:"authoritySiteRef"`
	AccountBinding   string `json:"accountBinding"`
	HomeAttestation  string `json:"homeAttestation"`
	FirstDevice      string `json:"firstDevice,omitempty"`
	AtHome           struct {
		Approval          string   `json:"approval"`
		Notify            []string `json:"notify"`
		UndoWindowSeconds int      `json:"undoWindowSeconds"`
	} `json:"atHome"`
	Away struct {
		Approval   string   `json:"approval"`
		Confirmers []string `json:"confirmers"`
	} `json:"away"`
	Completion                string   `json:"completion"`
	PrivilegedAccountPasskeys string   `json:"privilegedAccountPasskeys"`
	RequireDeviceGeneratedKey bool     `json:"requireDeviceGeneratedKey"`
	RequirePossessionProof    bool     `json:"requirePossessionProof"`
	CustodyClasses            []string `json:"custodyClasses"`
	MaxDevicesPerAccount      int      `json:"maxDevicesPerAccount"`
	RateLimit                 struct {
		Attempts      int `json:"attempts"`
		WindowSeconds int `json:"windowSeconds"`
	} `json:"rateLimit"`
	Revocation struct {
		ByPerson string   `json:"byPerson"`
		ByOwner  string   `json:"byOwner"`
		Ends     []string `json:"ends"`
	} `json:"revocation"`
	Lifetimes struct {
		RegistryEntryUnusedSeconds int `json:"registryEntryUnusedSeconds"`
		DeviceLifetimeSeconds      int `json:"deviceLifetimeSeconds"`
		DPoPProofSeconds           int `json:"dpopProofSeconds"`
		UserVerificationSeconds    int `json:"userVerificationSeconds"`
	} `json:"lifetimes"`
}

// RecordHomeEnrollmentPolicy records identity.deviceEnrollment of the plan
// Apply runs with for the core's enrollment routes. It runs on the host.
func RecordHomeEnrollmentPolicy(root string) error {
	plan, err := readAppliedHomeIdentityPlan(root)
	if err != nil {
		return err
	}
	policy := plan.Identity.DeviceEnrollment
	if len(policy) == 0 {
		policy = json.RawMessage("null")
	}
	return writeHomePrivate(root, homeEnrollmentPolicyPath, policy, false)
}

// RecordCloudHomeEnrollmentPolicy records the enrollment policy of a
// standalone Cloud home, which is its own Authority. Its StackSpec has no
// deviceEnrollment to choose: the rules are those of every home, except that
// nothing attests "at home" and the Owner's first device is admitted by their
// passkey. A home an earlier release set up gets the policy with its next
// Apply. It runs on the host.
func RecordCloudHomeEnrollmentPolicy(root string) error {
	plan, err := readAppliedHomeIdentityPlan(root)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(cloudHomeEnrollmentContract(plan.Identity.HumanAuthoritySiteRef))
	if err != nil {
		return err
	}
	return writeHomePrivate(root, homeEnrollmentPolicyPath, raw, false)
}

type appliedHomeIdentityPlan struct {
	Identity struct {
		HumanAuthoritySiteRef string          `json:"humanAuthoritySiteRef"`
		DeviceEnrollment      json.RawMessage `json:"deviceEnrollment"`
	} `json:"identity"`
}

func readAppliedHomeIdentityPlan(root string) (appliedHomeIdentityPlan, error) {
	var plan appliedHomeIdentityPlan
	raw, err := readHomePrivate(root, homeResolvedPlanPath, homeResolvedPlanMaxBytes)
	if err != nil {
		return plan, err
	}
	return plan, json.Unmarshal(raw, &plan)
}

func cloudHomeEnrollmentContract(authoritySiteRef string) homeDeviceEnrollmentContract {
	c := homeDeviceEnrollmentContract{
		Mode: "person", AuthoritySiteRef: authoritySiteRef, AccountBinding: "homelab-account",
		HomeAttestation: homeAttestationNone, FirstDevice: homeFirstDeviceOwner,
		Completion: "client-probes-every-enabled-path", PrivilegedAccountPasskeys: "device-bound-where-offered",
		RequireDeviceGeneratedKey: true, RequirePossessionProof: true,
		CustodyClasses:       []string{HomeCustodyHardware, HomeCustodyOSProtected, HomeCustodySoftware},
		MaxDevicesPerAccount: 16,
	}
	c.AtHome.Approval, c.AtHome.Notify = "automatic", []string{"own-devices", "owner"}
	c.AtHome.UndoWindowSeconds = int(HomeEnrollmentUndoWindow / time.Second)
	c.Away.Approval, c.Away.Confirmers = "step-up-confirmation", []string{"own-enrolled-device", "owner"}
	c.RateLimit.Attempts, c.RateLimit.WindowSeconds = 5, 3600
	c.Revocation.ByPerson, c.Revocation.ByOwner = "own-devices", "all-devices"
	c.Revocation.Ends = []string{"sessions", "app-passes", "app-oidc-sessions", "vpn-peers"}
	c.Lifetimes.RegistryEntryUnusedSeconds = int(HomeDeviceRegistryEntryUnused / time.Second)
	c.Lifetimes.DeviceLifetimeSeconds = int(HomeDeviceCredentialLifetime / time.Second)
	c.Lifetimes.DPoPProofSeconds = int(HomeDeviceProofWindow / time.Second)
	c.Lifetimes.UserVerificationSeconds = int(HomePrivilegedVerificationAge / time.Second)
	return c
}

// LoadHomeEnrollmentPolicy reads the recorded identity.deviceEnrollment of the
// applied plan and admits it only when it is exactly the person enrollment of
// the homelab identity target within the contract's bounds; anything else
// fails closed with ErrHomeEnrollmentUnavailable.
func LoadHomeEnrollmentPolicy(root string) (HomeEnrollmentPolicy, error) {
	raw, err := readHomePrivate(root, homeEnrollmentPolicyPath, homeEnrollmentPolicyMaxBytes)
	if err != nil {
		return HomeEnrollmentPolicy{}, ErrHomeEnrollmentUnavailable
	}
	var contract homeDeviceEnrollmentContract
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&contract) != nil || decoder.Decode(new(any)) != io.EOF {
		return HomeEnrollmentPolicy{}, ErrHomeEnrollmentUnavailable
	}
	if !admissibleHomeEnrollmentContract(contract) {
		return HomeEnrollmentPolicy{}, ErrHomeEnrollmentUnavailable
	}
	return HomeEnrollmentPolicy{
		AuthoritySiteRef:     contract.AuthoritySiteRef,
		MaxDevicesPerAccount: contract.MaxDevicesPerAccount, RateLimitAttempts: contract.RateLimit.Attempts,
		RateLimitWindow: time.Duration(contract.RateLimit.WindowSeconds) * time.Second,
		CustodyClasses:  append([]string(nil), contract.CustodyClasses...),
		FirstDevice:     contract.FirstDevice == homeFirstDeviceOwner,
	}, nil
}

func admissibleHomeEnrollmentContract(c homeDeviceEnrollmentContract) bool {
	if c.Mode != "person" || c.AuthoritySiteRef == "" || c.AccountBinding != "homelab-account" ||
		!(c.HomeAttestation == homeAttestationLANListener && c.FirstDevice == "") &&
			!(c.HomeAttestation == homeAttestationNone && c.FirstDevice == homeFirstDeviceOwner) ||
		c.AtHome.Approval != "automatic" || !slices.Equal(c.AtHome.Notify, []string{"own-devices", "owner"}) ||
		c.AtHome.UndoWindowSeconds != int(HomeEnrollmentUndoWindow/time.Second) ||
		c.Away.Approval != "step-up-confirmation" || !slices.Equal(c.Away.Confirmers, []string{"own-enrolled-device", "owner"}) ||
		c.Completion != "client-probes-every-enabled-path" || c.PrivilegedAccountPasskeys != "device-bound-where-offered" ||
		!c.RequireDeviceGeneratedKey || !c.RequirePossessionProof {
		return false
	}
	if c.MaxDevicesPerAccount < 1 || c.MaxDevicesPerAccount > 64 || c.RateLimit.Attempts < 1 || c.RateLimit.Attempts > 20 ||
		c.RateLimit.WindowSeconds < 60 || c.RateLimit.WindowSeconds > 86400 {
		return false
	}
	if len(c.CustodyClasses) == 0 || len(c.CustodyClasses) > 3 {
		return false
	}
	seen := map[string]bool{}
	for _, class := range c.CustodyClasses {
		if !validHomeCustody(class) || seen[class] {
			return false
		}
		seen[class] = true
	}
	if c.Revocation.ByPerson != "own-devices" || c.Revocation.ByOwner != "all-devices" ||
		!slices.Equal(c.Revocation.Ends, []string{"sessions", "app-passes", "app-oidc-sessions", "vpn-peers"}) {
		return false
	}
	return c.Lifetimes.RegistryEntryUnusedSeconds == int(HomeDeviceRegistryEntryUnused/time.Second) &&
		(c.Lifetimes.DeviceLifetimeSeconds == int(HomeDeviceCredentialLifetime/time.Second) ||
			c.Lifetimes.DeviceLifetimeSeconds == int(homeDeviceCredentialEarlierLifetime/time.Second)) &&
		c.Lifetimes.DPoPProofSeconds == int(HomeDeviceProofWindow/time.Second) &&
		c.Lifetimes.UserVerificationSeconds == int(HomePrivilegedVerificationAge/time.Second)
}
