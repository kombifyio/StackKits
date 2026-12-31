//go:build !linux

package hostperipheral

import (
	"context"
	"errors"
)

func (LinuxReader) ReadHost(context.Context) (Inventory, error) {
	return Inventory{}, errors.New("USB discovery needs a Linux host or an explicit host reader")
}
