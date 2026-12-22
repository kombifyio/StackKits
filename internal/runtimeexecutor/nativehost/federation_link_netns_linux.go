package nativehost

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// dialFromProcessNetwork connects to address as process pid would: from its
// network namespace, so the packets take a container's way into the host and
// its firewall. A socket keeps the namespace it was made in, so the connection
// is usable from any thread. The thread that entered the namespace is not
// handed back to the runtime; it ends with its goroutine.
func dialFromProcessNetwork(ctx context.Context, pid int, address string) (net.Conn, error) {
	type result struct {
		connection net.Conn
		err        error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		namespace, err := os.Open(fmt.Sprintf("/proc/%d/ns/net", pid))
		if err != nil {
			done <- result{err: err}
			return
		}
		defer func() { _ = namespace.Close() }()
		if err := unix.Setns(int(namespace.Fd()), unix.CLONE_NEWNET); err != nil {
			done <- result{err: err}
			return
		}
		connection, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", address)
		done <- result{connection, err}
	}()
	dialed := <-done
	return dialed.connection, dialed.err
}
