//go:build !unix

package stackblueprint

import "os"

// On platforms without Unix ownership and mode bits, rely on the operator's
// private profile ACL and the held-root checks for links and regular files.
func operatorControls(info os.FileInfo) bool {
	return info.IsDir() || info.Mode().IsRegular()
}
