//go:build !linux

package nativehost

func hostClockSynchronized() bool { return false }
