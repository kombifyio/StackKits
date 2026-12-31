//go:build !linux

package hostdrive

import "errors"

func attachedDevice(string) (device, number string, err error) {
	return "", "", errors.New("attached drives are supported on Linux servers only")
}
