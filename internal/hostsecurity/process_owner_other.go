//go:build !linux

package hostsecurity

import "os"

// processOwner knows no owner where there is no /proc.
func processOwner(os.FileInfo) (uint32, bool) { return 0, false }
