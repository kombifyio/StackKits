//go:build !linux

package hostconformance

func probeLinuxMemfdCreate() bool { return false }
