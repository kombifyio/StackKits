package federationdataplane

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"sync"
	"syscall"
	"time"
)

const (
	relayDialTimeout = 5 * time.Second
	// relayIdle outlasts the listener's own 60 s write and idle limits, so the
	// relay never cuts an answer the server still sends.
	relayIdle = 75 * time.Second
	// relayMaxConnections bounds the relay as a whole; on the Cloud no single
	// container may hold more than relayMaxPerSource of them. A joined server
	// reads the state every 15 s over one connection.
	relayMaxConnections = 64
	relayMaxPerSource   = 16
	// leaseCheck is how often the relay compares the time with its lease.
	leaseCheck = 5 * time.Second
)

// Run relays until ctx or the lease ends. An inactive descriptor serves
// nothing and returns at once.
func Run(ctx context.Context) error {
	descriptor, err := Load(ServicePath)
	if err != nil {
		return err
	}
	if !descriptor.Active {
		slog.Info("the inter-site link is stopped; the relay serves nothing")
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !time.Now().Before(descriptor.NotAfter) {
		slog.Warn("the inter-site link's lease has ended; the relay serves nothing", "notAfter", descriptor.NotAfter)
		return nil
	}
	go endWithLease(ctx, cancel, descriptor, func() (Descriptor, error) { return Load(ServicePath) })
	config := net.ListenConfig{Control: freeBind}
	listener, err := config.Listen(ctx, "tcp4", descriptor.Listen.String())
	if err != nil {
		return fmt.Errorf("federation data plane: %w", err)
	}
	slog.Info("inter-site relay listening", "role", descriptor.Role, "listen", descriptor.Listen.String(), "target", descriptor.Target.String())
	return Serve(ctx, listener, descriptor)
}

// endWithLease cancels once the wall clock has reached the lease's end, also
// when it got there by a correction or while the host slept. At every check it
// reads the descriptor again: a renewed lease rewrites it in place, and a
// valid descriptor that differs from the running one only by a later end
// extends the relay without closing a connection. Anything else waits for the
// next start.
func endWithLease(ctx context.Context, cancel context.CancelFunc, running Descriptor, reload func() (Descriptor, error)) {
	ticker := time.NewTicker(leaseCheck)
	defer ticker.Stop()
	notAfter := running.NotAfter
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			notAfter = renewedEnd(running, notAfter, reload)
			if !time.Now().Before(notAfter) {
				slog.Warn("the inter-site link's lease has ended; the relay stops", "notAfter", notAfter)
				cancel()
				return
			}
		}
	}
}

// renewedEnd is the end the relay enforces after reading its descriptor again.
func renewedEnd(running Descriptor, notAfter time.Time, reload func() (Descriptor, error)) time.Time {
	next, err := reload()
	if err != nil || !next.NotAfter.After(notAfter) {
		return notAfter
	}
	compare := next
	compare.NotAfter = running.NotAfter
	if !reflect.DeepEqual(compare, running) {
		return notAfter
	}
	slog.Info("the inter-site link's lease was renewed", "notAfter", next.NotAfter)
	return next.NotAfter
}

// Serve relays every admitted connection of listener to the descriptor's
// target and closes the listener and all connections when ctx ends.
func Serve(ctx context.Context, listener net.Listener, descriptor Descriptor) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	slots := &relaySlots{perSource: map[netip.Addr]int{}}
	var running sync.WaitGroup
	defer running.Wait()
	defer cancel()
	for {
		client, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Out of descriptors or an aborted handshake: keep serving.
			slog.Warn("inter-site relay accept failed", "error", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		source, admitted := slots.take(client.RemoteAddr(), descriptor)
		if !admitted {
			_ = client.Close()
			continue
		}
		if err := answerThroughLink(client, source, descriptor); err != nil {
			slog.Warn("inter-site relay refused a connection it cannot keep on the link", "error", err)
			slots.release(source)
			_ = client.Close()
			continue
		}
		running.Add(1)
		go func() {
			defer running.Done()
			defer slots.release(source)
			relay(ctx, client, descriptor)
		}()
	}
}

type relaySlots struct {
	mu        sync.Mutex
	total     int
	perSource map[netip.Addr]int
}

func (s *relaySlots) take(remote net.Addr, descriptor Descriptor) (netip.Addr, bool) {
	address, err := netip.ParseAddrPort(remote.String())
	if err != nil {
		return netip.Addr{}, false
	}
	source := address.Addr().Unmap()
	if descriptor.Role == RoleHome && !slices.Contains(descriptor.Sources, source) {
		return source, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.total >= relayMaxConnections || (descriptor.Role == RoleCloud && s.perSource[source] >= relayMaxPerSource) {
		return source, false
	}
	s.total++
	s.perSource[source]++
	return source, true
}

func (s *relaySlots) release(source netip.Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total--
	if s.perSource[source]--; s.perSource[source] <= 0 {
		delete(s.perSource, source)
	}
}

// answerThroughLink keeps Home's answers to the Cloud peer on the link: the
// peer's address is routed elsewhere once the interface is down. The node's own
// connections stay inside the host.
func answerThroughLink(client net.Conn, source netip.Addr, descriptor Descriptor) error {
	if descriptor.Role != RoleHome || source == descriptor.Listen.Addr() {
		return nil
	}
	socket, ok := client.(syscall.Conn)
	if !ok {
		return errors.New("federation data plane: the connection has no socket")
	}
	connection, err := socket.SyscallConn()
	if err != nil {
		return err
	}
	return throughLink(descriptor.Link)("", "", connection)
}

// relay carries one connection both ways. When the target cannot be reached
// the client's connection is closed without a byte: the relay speaks no
// protocol of its own. The Cloud reaches Home through the link's interface or
// not at all.
func relay(ctx context.Context, client net.Conn, descriptor Descriptor) {
	defer func() { _ = client.Close() }()
	target := descriptor.Target
	dialer := net.Dialer{Timeout: relayDialTimeout}
	if descriptor.Role == RoleCloud {
		dialer.Control = throughLink(descriptor.Link)
	}
	server, err := dialer.DialContext(ctx, "tcp4", target.String())
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("inter-site relay target unreachable", "target", target.String(), "error", err)
		}
		return
	}
	defer func() { _ = server.Close() }()
	stop := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = server.Close()
	})
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		carry(server, client)
	}()
	carry(client, server)
	<-done
}

// carry copies one direction until it ends and then ends that direction only,
// so a client that closes its sending half still reads the answer. A direction
// that is broken, or idle for relayIdle, closes the whole connection.
func carry(to, from net.Conn) {
	buffer := make([]byte, 16<<10)
	for {
		_ = from.SetReadDeadline(time.Now().Add(relayIdle))
		count, readErr := from.Read(buffer)
		if count > 0 {
			_ = to.SetWriteDeadline(time.Now().Add(relayIdle))
			if _, err := to.Write(buffer[:count]); err != nil {
				_ = to.Close()
				_ = from.Close()
				return
			}
		}
		if readErr == nil {
			continue
		}
		if half, ok := to.(interface{ CloseWrite() error }); ok && errors.Is(readErr, io.EOF) {
			_ = half.CloseWrite()
			return
		}
		_ = to.Close()
		_ = from.Close()
		return
	}
}
