// Package platformdeploy contains the StackKit boundary for PaaS delivery.
// OpenTofu owns platform installation; StackKit-owned/default L3 applications
// are PaaS-intended, while customer-installed applications outside the manifest
// are state-unmanaged by StackKit.
//
// It is the Coolify API client of the optional Layer-3 extension (ADR-0054):
// the Marketplace and the StackAction supplemental-node and platform-app paths.
// Node bootstrap uses only inline SSH keys; it never reads a key file.
package platformdeploy
