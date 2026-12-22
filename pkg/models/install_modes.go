package models

import "strings"

// NormalizeInstallMode maps public and legacy install-mode values onto the
// current three-mode contract.
func NormalizeInstallMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", InstallModeBootstrapped, InstallModeSimpleLegacy:
		return InstallModeBootstrapped
	case InstallModeBare:
		return InstallModeBare
	case InstallModeAdvanced, InstallModeTerramate, InstallModeAdvancedTM:
		return InstallModeAdvanced
	default:
		return strings.ToLower(strings.TrimSpace(mode))
	}
}

func IsKnownInstallMode(mode string) bool {
	switch NormalizeInstallMode(mode) {
	case InstallModeBare, InstallModeBootstrapped, InstallModeAdvanced:
		return true
	default:
		return false
	}
}

func IsLegacyInstallMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case InstallModeSimpleLegacy, InstallModeTerramate, InstallModeAdvancedTM:
		return true
	default:
		return false
	}
}

func IsAdvancedLifecycleInstallMode(mode string) bool {
	switch NormalizeInstallMode(mode) {
	case InstallModeAdvanced:
		return true
	default:
		return false
	}
}

func (s *StackSpec) EffectiveInstallMode() string {
	if s == nil {
		return InstallModeDefault
	}
	return NormalizeInstallMode(s.Mode)
}

func (s *StackSpec) UsesAdvancedIAC() bool {
	return s != nil && IsAdvancedLifecycleInstallMode(s.Mode)
}

func NormalizeSetupPolicy(policy string) string {
	return strings.ToLower(strings.TrimSpace(policy))
}

func IsKnownSetupPolicy(policy string) bool {
	switch NormalizeSetupPolicy(policy) {
	case "", SetupPolicyManual, SetupPolicyOnDemand, SetupPolicyAutomatic:
		return true
	default:
		return false
	}
}
