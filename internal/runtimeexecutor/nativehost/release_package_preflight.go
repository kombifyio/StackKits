package nativehost

import (
	"debug/buildinfo"
	"errors"
	"io"
	"os"
	"runtime"
)

// VerifyLocalReleasePackage checks the server binary that Core and the
// Marketplace integration take from the running CLI's release. It performs
// no download, execution or staging. Callers decide whether their selected
// convergence includes a consumer of this package.
//
// This establishes local availability and readability, not release provenance;
// the caller remains responsible for authenticating its installed release.
func VerifyLocalReleasePackage() error {
	path, err := resolveCoreStackKitServerBinary(releaseStackKitServerBinary)
	if err != nil {
		return errors.New("stackkit-server is missing or not executable")
	}
	entry, err := os.Lstat(path)
	if err != nil || !entry.Mode().IsRegular() {
		return errors.New("stackkit-server must be a regular file in the local StackKits release package")
	}
	file, err := os.Open(path) // #nosec G304 -- resolved beside the running release CLI
	if err != nil {
		return errors.New("cannot open stackkit-server")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(entry, info) || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Size() == 0 {
		return errors.New("the local stackkit-server release binary is not a nonempty executable regular file")
	}
	if !validLocalServerFormat(file) {
		return errors.New("stackkit-server is the wrong program or platform, or its build metadata is unreadable")
	}
	if _, err := io.Copy(io.Discard, file); err != nil {
		return errors.New("cannot read stackkit-server")
	}
	after, err := file.Stat()
	current, pathErr := os.Lstat(path)
	if err != nil || pathErr != nil || !os.SameFile(info, after) || !os.SameFile(info, current) ||
		info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) ||
		!current.Mode().IsRegular() || current.Mode().Perm()&0o111 == 0 {
		return errors.New("stackkit-server changed during verification")
	}
	return nil
}

// Reject another command renamed to stackkit-server as well as a server
// built for a different platform. Build metadata never replaces the signed
// release index or authenticates the bytes of a downloaded archive.
func validLocalServerFormat(file *os.File) bool {
	info, err := buildinfo.Read(file)
	if err != nil || info.Path != "github.com/kombifyio/stackkits/cmd/stackkit-server" {
		return false
	}
	var system, arch string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			system = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	return system == runtime.GOOS && arch == runtime.GOARCH
}
