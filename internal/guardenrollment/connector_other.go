//go:build !linux

package guardenrollment

func readExecutorIdentity() (Enrollment, error) { return Enrollment{}, ErrAbsent }
