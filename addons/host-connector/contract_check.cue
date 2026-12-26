// Contract checks: each _assert* unifies only when its property holds; `cue
// vet` fails otherwise.
package hostconnector

import "strings"

// Off until the owner pairs the server.
_assertOffByDefault:         true & (Contract.enabled == false)
_assertOffByDefaultMetadata: true & (#AddonCatalogMetadata.default == false)

// The unit holds no secret and no pairing value.
_assertUnitWithoutToken:    false & strings.Contains(Contract.service.unit, Contract.pairing.secret.env)
_pairingInUnit:             [for _, setting in Contract.pairing.settings if strings.Contains(Contract.service.unit, setting.env) {setting.env}]
_assertUnitWithoutSettings: true & (len(_pairingInUnit) == 0)

// The secret is no stored setting.
_secretSettings:        [for _, setting in Contract.pairing.settings if setting.env == Contract.pairing.secret.env {setting.env}]
_assertSecretNotStored: true & (len(_secretSettings) == 0)

// Least privilege and an end without a restart loop once the pairing is over.
_assertNoNewPrivileges: true & strings.Contains(Contract.service.unit, "\nNoNewPrivileges=yes\n")
_assertReadOnlySystem:  true & strings.Contains(Contract.service.unit, "\nProtectSystem=strict\n")
_assertUnpairedStays:   true & strings.Contains(Contract.service.unit, "\nRestartPreventExitStatus=3\n")
