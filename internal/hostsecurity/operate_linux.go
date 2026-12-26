//go:build linux

package hostsecurity

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

const (
	operateCommandLimit = 45 * time.Second
	operateKillGrace    = 3 * time.Second
	operateMaxRequest   = 64 << 10
	// operateTimeoutExit is the exit status GNU timeout uses.
	operateTimeoutExit = 124
)

// requestOperate is the unprivileged side: it passes the request and its own
// standard streams to the root side and returns the command's exit status.
func requestOperate(request operateRequest) int {
	payload, err := json.Marshal(request)
	if err != nil {
		return 1
	}
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: operateSocket, Net: "unix"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "the repair session is not available on this server")
		return 1
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(operateCommandLimit + 2*operateKillGrace)); err != nil {
		return 1
	}
	message := append(payload, '\n')
	written, _, err := conn.WriteMsgUnix(message, unix.UnixRights(0, 1, 2), nil)
	if err != nil {
		return 1
	}
	if written < len(message) {
		if _, err := conn.Write(message[written:]); err != nil {
			return 1
		}
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		fmt.Fprintln(os.Stderr, "the repair session refused or ended without a result; repairs are also refused for the first minute after the server started")
		return 1
	}
	var reply operateReply
	if json.Unmarshal(line, &reply) != nil || reply.Exit < 0 || reply.Exit > 255 {
		return 1
	}
	return reply.Exit
}

// serveOperate is the root side, started by systemd inside the fence with one
// connection as standard input. It trusts nothing the launcher checked.
func serveOperate() int {
	if os.Geteuid() != 0 {
		return 1
	}
	listener, err := net.FileConn(os.Stdin)
	if err != nil {
		return 1
	}
	conn, ok := listener.(*net.UnixConn)
	if !ok || !operatePeer(conn) {
		fmt.Fprintln(os.Stderr, "operate session refused: the peer is not the operate login")
		return 1
	}
	defer func() { _ = conn.Close() }()
	request, streams, err := receiveOperate(conn)
	defer func() {
		for _, stream := range streams {
			_ = stream.Close()
		}
	}()
	if err != nil {
		fmt.Fprintln(os.Stderr, "operate session refused:", err)
		return 1
	}
	exit := 1
	if request.Probe {
		if err := proveOperateFence(streams[1]); err != nil {
			_, _ = fmt.Fprintln(streams[2], err)
		} else {
			exit = 0
		}
	} else {
		cert := operateLogin.admittedCertificate(request.Certificate)
		if err := admitOperateCommand(cert, request.Command); err != nil {
			fmt.Fprintln(os.Stderr, "operate session refused:", err)
			return 1
		}
		fmt.Fprintf(os.Stderr, "operate session: serial=%d key_id=%q\n", cert.Serial, cert.KeyId)
		exit = runOperateCommand(conn, request.Command, streams)
	}
	reply, err := json.Marshal(operateReply{Exit: exit})
	if err != nil {
		return 1
	}
	if _, err := conn.Write(append(reply, '\n')); err != nil {
		return 1
	}
	return 0
}

// admitOperateCommand lets a certificate run the command its receipt recorded,
// once. The use is recorded before the command starts, so a second connection
// is refused also while the first still runs.
func admitOperateCommand(cert *ssh.Certificate, command string) error {
	session, ok := sessionOf(cert)
	if !ok || !validAgentCommand(command) {
		return errors.New("certificate or command not admitted")
	}
	if !session.admits(command) {
		return errors.New("the certificate was signed for another command")
	}
	// The record of used certificates is lost with a reboot, so a certificate
	// that can be older than the last one is refused.
	var uptime unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &uptime); err != nil {
		return err
	}
	now := time.Now()
	if signedBeforeStart(cert, now.Add(-time.Duration(uptime.Nano()))) {
		return errors.New("the certificate can be from before this server started")
	}
	return claimSession(operateUsed, session.operation, cert.Serial, now)
}

// operatePeer admits only a process of the operate account.
func operatePeer(conn *net.UnixConn) bool {
	account, err := user.Lookup(operateUser)
	if err != nil {
		return false
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	var peer *unix.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		peer, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) // #nosec G115 -- a file descriptor fits an int
	}); err != nil || peerErr != nil {
		return false
	}
	return peer.Uid != 0 && strconv.FormatUint(uint64(peer.Uid), 10) == account.Uid
}

func receiveOperate(conn *net.UnixConn) (operateRequest, []*os.File, error) {
	var streams []*os.File
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return operateRequest{}, nil, err
	}
	var message []byte
	buffer, control := make([]byte, operateMaxRequest), make([]byte, unix.CmsgSpace(3*4))
	for !strings.HasSuffix(string(message), "\n") {
		count, controlCount, _, _, err := conn.ReadMsgUnix(buffer, control)
		if err != nil {
			return operateRequest{}, streams, errors.New("the request is incomplete")
		}
		received, err := receivedStreams(control[:controlCount])
		streams = append(streams, received...)
		if err != nil {
			return operateRequest{}, streams, err
		}
		message = append(message, buffer[:count]...)
		if count == 0 || len(message) > operateMaxRequest {
			return operateRequest{}, streams, errors.New("the request is incomplete or too large")
		}
	}
	if len(streams) != 3 {
		return operateRequest{}, streams, errors.New("the request carries no standard streams")
	}
	var request operateRequest
	if err := json.Unmarshal(message, &request); err != nil {
		return operateRequest{}, streams, errors.New("the request is not readable")
	}
	return request, streams, conn.SetReadDeadline(time.Time{})
}

func receivedStreams(control []byte) ([]*os.File, error) {
	messages, err := unix.ParseSocketControlMessage(control)
	if err != nil {
		return nil, err
	}
	var streams []*os.File
	for index := range messages {
		fds, err := unix.ParseUnixRights(&messages[index])
		if err != nil {
			return streams, err
		}
		for _, fd := range fds {
			unix.CloseOnExec(fd)
			streams = append(streams, os.NewFile(uintptr(fd), "stream")) // #nosec G115 -- the kernel returned this descriptor
		}
	}
	return streams, nil
}

// runOperateCommand runs one shell command in its own process group and ends
// that group at the time limit or when the login goes away. Work the command
// moved to a session of its own stays inside the unit until the unit ends.
func runOperateCommand(conn *net.UnixConn, command string, streams []*os.File) int {
	process := exec.Command(operateBash, "-c", command) // #nosec G204 -- running the admitted command is this function's purpose
	process.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/tmp", "USER=root", "LOGNAME=root",
		"LC_ALL=C.UTF-8", "TERM=dumb", "PAGER=cat", "SYSTEMD_PAGER=", "DEBIAN_FRONTEND=noninteractive",
	}
	process.Dir = "/"
	process.Stdin, process.Stdout, process.Stderr = streams[0], streams[1], streams[2]
	process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := process.Start(); err != nil {
		return 126
	}
	done := make(chan struct{})
	go func() {
		_ = process.Wait()
		close(done)
	}()
	gone := make(chan struct{})
	go func() {
		_, _ = conn.Read(make([]byte, 1))
		close(gone)
	}()
	limit := time.NewTimer(operateCommandLimit)
	defer limit.Stop()
	select {
	case <-done:
		return exitStatus(process.ProcessState)
	case <-limit.C:
	case <-gone:
	}
	_ = syscall.Kill(-process.Process.Pid, syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(operateKillGrace):
		_ = syscall.Kill(-process.Process.Pid, syscall.SIGKILL)
		<-done
	}
	return operateTimeoutExit
}

func exitStatus(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}

// proveOperateFence checks from inside the fence that a repair works and that
// each direct way around it is closed. It proves this unit on this host, not
// that a hostile root command is contained (ADR-0058).
func proveOperateFence(out *os.File) error {
	marker, err := os.CreateTemp("/var/tmp", ".stackkit-operate-probe-*")
	if err != nil {
		return errors.New("root cannot write a system directory")
	}
	_ = marker.Close()
	if err := os.Remove(marker.Name()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "systemctl", "show", "--property=Version").Run(); err != nil {
		return errors.New("systemd does not answer the repair session")
	}
	_, _ = fmt.Fprintln(out, "root repair ready")

	unit, err := os.ReadFile(operateServicePath)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(unit), "\n") {
		if path, ok := strings.CutPrefix(line, hiddenPathsKey+"-"); ok && !emptyInFence(path) {
			return fmt.Errorf("%s is readable", path)
		}
	}
	for _, path := range []string{"/proc/1/environ", "/proc/1/root/etc/passwd", "/home", "/root"} {
		if !emptyInFence(path) {
			return fmt.Errorf("%s is readable", path)
		}
	}
	_, _ = fmt.Fprintln(out, "custody read refused")

	if err := unix.Unmount(operateServicePath, unix.MNT_DETACH); !errors.Is(err, unix.EPERM) {
		return errors.New("a mount of the fence can be removed")
	}
	_, _ = fmt.Fprintln(out, "unmount refused")

	// A datagram reports the cgroup rule at once; a refused TCP connect only
	// times out. 192.0.2.1 is a documentation address.
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return fmt.Errorf("the network rule cannot be checked: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("probe")); !errors.Is(err, unix.EPERM) {
		return errors.New("the network rule does not hold on this kernel")
	}
	_, _ = fmt.Fprintln(out, "onward connection refused")
	return nil
}

// emptyInFence reports that a path is absent or yields nothing. systemd puts an
// empty node of the same type over a hidden path, which root can still open.
func emptyInFence(path string) bool {
	info, err := os.Stat(path) // #nosec G703 -- fixed paths and the paths of the installed, root-owned unit
	if err != nil {
		return true
	}
	switch {
	case info.IsDir():
		entries, _ := os.ReadDir(path)
		return len(entries) == 0
	case info.Mode()&os.ModeSocket != 0:
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			_ = conn.Close()
		}
		return err != nil
	case info.Mode().IsRegular():
		data, _ := os.ReadFile(path) // #nosec G304 G703 -- fixed paths and the paths of the installed, root-owned unit
		return len(data) == 0
	}
	return true
}
