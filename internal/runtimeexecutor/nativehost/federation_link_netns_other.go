//go:build !linux

package nativehost

import (
	"context"
	"errors"
	"net"
)

func dialFromProcessNetwork(context.Context, int, string) (net.Conn, error) {
	return nil, errors.New("federation: the container's network is reachable on Linux only")
}
