//go:build !linux

package hostdrive

import "context"

func writeNASProbeAsUser(context.Context, string, uint32, uint32) error {
	return nil
}
