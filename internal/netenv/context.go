// Package netenv provides network environment detection and NodeContext resolution.
package netenv

import (
	"github.com/kombifyio/stackkits/pkg/models"
)

// ContextInput holds the inputs used for NodeContext resolution.
type ContextInput struct {
	// NetworkEnv is the detected network environment (home/vps/cloud).
	NetworkEnv models.NetworkEnvironment
	// Arch is the CPU architecture (from runtime.GOARCH or detected on target).
	Arch string
	// CPUCores is the number of CPU cores (0 if unknown).
	CPUCores int
	// MemoryGB is the total system memory in GB (0 if unknown).
	MemoryGB float64
}
