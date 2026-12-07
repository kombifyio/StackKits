// Package platformdeploy contains the StackKit boundary for PaaS delivery.
// OpenTofu owns platform installation; StackKit-owned/default L3 applications
// are PaaS-intended, while customer-installed applications outside the manifest
// are state-unmanaged by StackKit.
//
// Fallback executor per ADR-0045 §6, scheduled for sequenced retirement by
// ADR-0054: the in-house Komodo, Coolify and Dokploy HTTP adapters stay live
// for the StackAction supplemental-node and platform-app paths and their
// executor callers until each platform's replacement has real-host parity.
// Node bootstrap uses only inline SSH keys; it never reads a key file.
package platformdeploy
