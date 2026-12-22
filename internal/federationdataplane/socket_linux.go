package federationdataplane

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// freeBind lets the relay bind before its address exists: the tunnel
// interface and the Docker bridge may come up after the service at boot.
func freeBind(_, _ string, connection syscall.RawConn) error {
	var optionErr error
	if err := connection.Control(func(descriptor uintptr) {
		optionErr = unix.SetsockoptInt(int(descriptor), unix.IPPROTO_IP, unix.IP_FREEBIND, 1)
	}); err != nil {
		return err
	}
	return optionErr
}

// throughLink binds a socket to the link's interface. Without it the kernel
// would send the relay's traffic by the default route once the interface is
// gone or down. An unprivileged process may do this since Linux 5.7; on an
// older kernel the relay fails closed.
func throughLink(link string) func(_, _ string, connection syscall.RawConn) error {
	return func(_, _ string, connection syscall.RawConn) error {
		var optionErr error
		if err := connection.Control(func(descriptor uintptr) {
			optionErr = unix.SetsockoptString(int(descriptor), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, link)
		}); err != nil {
			return err
		}
		return optionErr
	}
}
