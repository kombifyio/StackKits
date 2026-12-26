//go:build !windows

package remotereach

import "syscall"

// openPlain opens no link and does not wait for the other end of a pipe that
// took the file's place.
const openPlain = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
