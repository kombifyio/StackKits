package nativehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/moby/profiles/seccomp"
	"github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"
)

// fallocate takes the whole disk in one call, before any watch can look. The
// containers of a trial therefore do not run it: seccomp hands the call to the
// trial, which makes the file as long as asked without reserving its content.
// The program sees the success it needs (PostgreSQL ends without it), and its
// data takes space when it is written.

// trialSeccompProfile is the default profile of Docker without the calls that
// reserve disk space: fallocate waits for the listener at socket, and the older
// ioctl family for the same (type 'X', FS_IOC_RESVSP) is refused. io_uring,
// which could do both, is closed in the default profile already.
func trialSeccompProfile(socket string) ([]byte, error) {
	profile := seccomp.DefaultProfile()
	for _, rule := range profile.Syscalls {
		rule.Names = slices.DeleteFunc(rule.Names, func(name string) bool { return name == "fallocate" || name == "ioctl" })
	}
	profile.Syscalls = append(profile.Syscalls, &seccomp.Syscall{LinuxSyscall: specs.LinuxSyscall{Names: []string{"fallocate"}, Action: specs.ActNotify}})
	// seccomp cannot compare a part of an argument for being different. One rule
	// for each bit of the type allows every type that differs from 'X' in it.
	for bit := uint64(1 << 8); bit < 1<<16; bit <<= 1 {
		profile.Syscalls = append(profile.Syscalls, &seccomp.Syscall{LinuxSyscall: specs.LinuxSyscall{
			Names: []string{"ioctl"}, Action: specs.ActAllow,
			Args: []specs.LinuxSeccompArg{{Index: 1, Value: bit, ValueTwo: ^uint64('X'<<8) & bit, Op: specs.OpMaskedEqual}},
		}})
	}
	profile.ListenerPath = socket
	return json.Marshal(profile)
}

// trialAllocations answers the fallocate calls of all containers of a trial. It
// also holds their processes, because nothing ends them faster.
type trialAllocations struct {
	socket *net.UnixListener
	closed chan struct{}
	open   sync.WaitGroup
	// refuse ends the trial, because a container is out of reach.
	refuse func(error)

	lock      sync.Mutex
	processes map[int]struct{}
	killed    bool
}

// answerTrialAllocations listens at socket. The container runtime connects for
// every container and every health check it starts, and hands over the
// descriptor on which the kernel reports their calls. Only root can connect.
func answerTrialAllocations(socket string, refuse func(error)) (*trialAllocations, error) {
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(socket, 0o600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	a := &trialAllocations{socket: listener, closed: make(chan struct{}), refuse: refuse, processes: map[int]struct{}{}}
	a.open.Go(func() {
		for {
			connection, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			calls, process, err := receiveTrialCalls(connection)
			if err != nil {
				a.refuse(err)
			} else {
				a.hold(process)
				a.open.Go(func() {
					defer a.release(process)
					a.answer(calls)
				})
			}
			_ = connection.Close()
		}
	})
	return a, nil
}

// Close ends the trial: a container nobody answers and watches any more must
// not go on until it is removed.
func (a *trialAllocations) Close() {
	a.Kill()
	close(a.closed)
	_ = a.socket.Close()
	a.open.Wait()
}

// Kill ends every container of the trial at once, also one that is just
// starting: with its first process the kernel ends all others in it.
func (a *trialAllocations) Kill() {
	a.lock.Lock()
	defer a.lock.Unlock()
	a.killed = true
	for process := range a.processes {
		_ = unix.PidfdSendSignal(process, unix.SIGKILL, nil, 0)
	}
}

func (a *trialAllocations) hold(process int) {
	a.lock.Lock()
	defer a.lock.Unlock()
	a.processes[process] = struct{}{}
	if a.killed {
		_ = unix.PidfdSendSignal(process, unix.SIGKILL, nil, 0)
	}
}

func (a *trialAllocations) release(process int) {
	a.lock.Lock()
	defer a.lock.Unlock()
	delete(a.processes, process)
	_ = unix.Close(process)
}

// receiveTrialCalls takes the one descriptor the runtime sends with the state
// of the container, and a handle of the process it starts, which waits so long.
func receiveTrialCalls(connection *net.UnixConn) (calls, process int, err error) {
	if err = connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return -1, -1, err
	}
	message, rights := make([]byte, 256<<10), make([]byte, unix.CmsgSpace(4*4))
	size, n, _, _, err := connection.ReadMsgUnix(message, rights)
	if err != nil {
		return -1, -1, err
	}
	messages, err := unix.ParseSocketControlMessage(rights[:n])
	if err != nil {
		return -1, -1, err
	}
	received := []int{}
	for _, message := range messages {
		if descriptors, err := unix.ParseUnixRights(&message); err == nil {
			received = append(received, descriptors...)
		}
	}
	var state specs.ContainerProcessState
	process = -1
	if err = json.Unmarshal(message[:size], &state); err == nil && len(received) == 1 {
		process, err = unix.PidfdOpen(state.Pid, 0)
	}
	if process == -1 {
		for _, descriptor := range received {
			_ = unix.Close(descriptor)
		}
		return -1, -1, errors.Join(errors.New("the container runtime sent no process with its seccomp descriptor"), err)
	}
	return received[0], process, nil
}

// trialCall and trialCallAnswer are seccomp_notif and seccomp_notif_resp of
// linux/seccomp.h.
type trialCall struct {
	id                 uint64
	pid, flags         uint32
	number             int32
	arch               uint32
	instructionPointer uint64
	args               [6]uint64
}

type trialCallAnswer struct {
	id    uint64
	value int64
	errno int32
	flags uint32
}

func trialCallControl(calls int, request uintptr, argument unsafe.Pointer) unix.Errno {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(calls), request, uintptr(argument))
	return errno
}

// answer serves the calls of one container until it ended or the trial did.
func (a *trialAllocations) answer(calls int) {
	defer func() { _ = unix.Close(calls) }()
	for {
		select {
		case <-a.closed:
			return
		default:
		}
		ready := []unix.PollFd{{Fd: int32(calls), Events: unix.POLLIN}} // #nosec G115 -- a descriptor
		if n, err := unix.Poll(ready, 200); n <= 0 {
			if err != nil && !errors.Is(err, unix.EINTR) {
				a.refuse(err)
				return
			}
			continue
		}
		if ready[0].Revents&unix.POLLIN == 0 {
			return // no process of the container is left
		}
		var call trialCall
		switch errno := trialCallControl(calls, unix.SECCOMP_IOCTL_NOTIF_RECV, unsafe.Pointer(&call)); errno { // #nosec G103 -- the kernel fills the struct
		case 0:
		case unix.EINTR, unix.ENOENT: // the caller ended meanwhile
			continue
		default:
			a.refuse(errno)
			return
		}
		answer := trialCallAnswer{id: call.id, errno: -int32(growTrialFile(calls, &call))}  // #nosec G115 -- an errno
		_ = trialCallControl(calls, unix.SECCOMP_IOCTL_NOTIF_SEND, unsafe.Pointer(&answer)) // #nosec G103 -- the kernel reads the struct
	}
}

// growTrialFile does what a program needs of fallocate without what it costs:
// it writes the last block alone, which makes the file as long as asked. It
// never shortens a file and never touches data. What is no plain reservation is
// not supported, as on many file systems.
func growTrialFile(calls int, call *trialCall) unix.Errno {
	offset, length := int64(call.args[2]), int64(call.args[3]) // #nosec G115 -- checked below
	switch mode := uint32(call.args[1]); {                     // #nosec G115 -- the kernel reads 32 bits as well
	case call.arch != trialCallArch():
		return unix.EOPNOTSUPP
	case offset < 0 || length <= 0:
		return unix.EINVAL
	case length > math.MaxInt64-offset:
		return unix.EFBIG
	case mode == unix.FALLOC_FL_KEEP_SIZE:
		return 0
	case mode != 0:
		return unix.EOPNOTSUPP
	}
	file, err := trialCallFile(call)
	if errors.Is(err, unix.EBADF) {
		return unix.EBADF
	}
	if err != nil {
		return unix.EOPNOTSUPP
	}
	defer func() { _ = unix.Close(file) }()
	// The program still waits for this answer, so its process ID was not reused.
	if errno := trialCallControl(calls, unix.SECCOMP_IOCTL_NOTIF_ID_VALID, unsafe.Pointer(&call.id)); errno != 0 { // #nosec G103 -- the kernel reads the ID
		return errno
	}
	// A memory file without a size would take memory of the server here, not of
	// the container.
	var disk unix.Statfs_t
	if err = unix.Fstatfs(file, &disk); err != nil || disk.Type == unix.HUGETLBFS_MAGIC || disk.Type == unix.TMPFS_MAGIC && disk.Blocks == 0 {
		return unix.EOPNOTSUPP
	}
	for {
		var errno unix.Errno
		switch err = unix.Fallocate(file, 0, offset+length-1, 1); {
		case err == nil:
			return 0
		case errors.Is(err, unix.EINTR):
		case errors.As(err, &errno):
			return errno
		default:
			return unix.EOPNOTSUPP
		}
	}
}

// trialCallFile opens the file the program named in its call.
func trialCallFile(call *trialCall) (int, error) {
	// The kernel names the thread; its descriptors belong to the process.
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", call.pid)) // #nosec G304 -- a number
	if err != nil {
		return -1, err
	}
	_, rest, _ := strings.Cut(string(status), "\nTgid:")
	line, _, _ := strings.Cut(rest, "\n")
	process, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		return -1, err
	}
	handle, err := unix.PidfdOpen(process, 0)
	if err != nil {
		return -1, err
	}
	defer func() { _ = unix.Close(handle) }()
	return unix.PidfdGetfd(handle, int(int32(call.args[0])), 0) // #nosec G115 -- the kernel reads 32 bits as well
}

// trialCallArch is the one architecture whose argument layout is known here. A
// 32-bit program splits its arguments differently.
func trialCallArch() uint32 {
	switch runtime.GOARCH {
	case "amd64":
		return unix.AUDIT_ARCH_X86_64
	case "arm64":
		return unix.AUDIT_ARCH_AARCH64
	}
	return 0
}
