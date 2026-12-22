package nativehost

import "syscall"

// hostClockSynchronized reports whether the kernel holds its clock as
// synchronized. After a start it does not until a time client has set it; a
// host without a client that tells the kernel never does. A state that cannot
// be read counts as not synchronized.
func hostClockSynchronized() bool {
	const (
		timeError      = 5    // TIME_ERROR
		unsynchronized = 0x40 // STA_UNSYNC
	)
	var clock syscall.Timex
	state, err := syscall.Adjtimex(&clock)
	return err == nil && state != timeError && clock.Status&unsynchronized == 0
}
