//go:build !linux

package hostpreflight

import "errors"

func installAPTFile(FileChange) (bool, error) {
	return false, errors.New("APT host remediation requires Linux")
}
