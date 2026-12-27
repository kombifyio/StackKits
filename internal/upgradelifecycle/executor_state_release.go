package upgradelifecycle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/releaseindex"
)

func validateExecutorStateRelease(release ExecutorStateRelease) error {
	if release.Authority == ExecutorStateReleaseRunningExecutable {
		// The running executable has no archive, SBOM, index or attestation
		// identity; its captured executable blob digest is its identity.
		if strings.TrimSpace(release.Kit) == "" || !executorStateVersionPattern.MatchString(release.Version) ||
			strings.TrimSpace(release.Platform.OS) == "" || strings.TrimSpace(release.Platform.Arch) == "" ||
			release != (ExecutorStateRelease{
				Authority: release.Authority, Kit: release.Kit, Version: release.Version,
				Channel: release.Channel, Platform: release.Platform,
			}) {
			return errors.New("executor state: running executable release identity is incomplete or carries archive identity")
		}
		return nil
	}
	if release.Authority != "" || strings.TrimSpace(release.Kit) == "" || !executorStateVersionPattern.MatchString(release.Version) ||
		strings.TrimSpace(string(release.Channel)) == "" ||
		strings.TrimSpace(release.Platform.OS) == "" || strings.TrimSpace(release.Platform.Arch) == "" ||
		!validExecutorStateDigest(release.ArchiveSHA256) ||
		!validExecutorStateDigest(release.SBOMSHA256) ||
		!validExecutorStateDigest(release.IndexSHA256) ||
		!validExecutorStateDigest(release.IndexAttestationSHA256) ||
		!validExecutorStateDigest(release.AttestationSHA256) ||
		!validExecutorStateDigest(release.TrustedRootSHA256) ||
		strings.TrimSpace(release.AttestationIssuer) == "" ||
		strings.TrimSpace(release.CertificateIdentity) == "" ||
		strings.TrimSpace(release.AttestationSubject) == "" ||
		strings.TrimSpace(release.PredicateType) == "" {
		return errors.New("executor state: verified source release identity is incomplete")
	}
	return nil
}

// verifyExecutorStateReleaseProof binds the captured executables to the
// verified installed release. A release that ships stackkit-server must be
// captured with exactly that server, so its recovery Apply can run the Core.
func verifyExecutorStateReleaseProof(
	proof releaseindex.VerifiedInstallation,
	executable ExecutorStateExecutableInput,
) (ExecutorStateRelease, error) {
	return verifyExecutorStateCaptureRelease(proof, nil, executable)
}

// verifyExecutorStateCaptureRelease selects the release proof of a capture:
// the running executable when the capture carries one, else the verified
// installed release.
func verifyExecutorStateCaptureRelease(
	proof releaseindex.VerifiedInstallation,
	running *RunningExecutableRelease,
	executable ExecutorStateExecutableInput,
) (ExecutorStateRelease, error) {
	if running != nil {
		return verifyRunningExecutableReleaseProof(running, executable)
	}
	executableBytes := executable.Blob.Data
	if len(executableBytes) == 0 || len(executableBytes) > executorStateMaxBlobBytes {
		return ExecutorStateRelease{}, errors.New("executor state: exact recovery executable bytes are required")
	}
	release, archiveExecutable, archiveServer, err := inspectVerifiedReleaseExecutables(proof, "")
	if err != nil {
		return ExecutorStateRelease{}, err
	}
	if !bytes.Equal(archiveExecutable, executableBytes) {
		return ExecutorStateRelease{}, errors.New(
			"executor state: recovery executable differs from verified installed release",
		)
	}
	var capturedServer []byte
	if executable.Server != nil {
		capturedServer = executable.Server.Data
	}
	if (archiveServer == nil) != (executable.Server == nil) || !bytes.Equal(archiveServer, capturedServer) {
		return ExecutorStateRelease{}, errors.New(
			"executor state: recovery stackkit-server differs from verified installed release",
		)
	}
	return release, nil
}

// ReleaseExecutablesFromVerifiedRelease returns the exact stackkit and
// stackkit-server executables of an offline-verified installed release. The
// server is nil for a release that does not ship one. The v2 Core runs that
// server, so an upgrade stages it beside the target stackkit executable.
func ReleaseExecutablesFromVerifiedRelease(
	proof releaseindex.VerifiedInstallation,
) (cli, server []byte, err error) {
	_, cli, server, err = inspectVerifiedReleaseExecutables(proof, "")
	return cli, server, err
}

// ReleaseExecutablesWithOpenTofu is ReleaseExecutablesFromVerifiedRelease
// that also writes the release's packaged OpenTofu, when it ships one, into
// the private directory dir. A release CLI resolves tofu beside its own
// executable, so a release run from dir executes the OpenTofu it was released
// with. Releases that predate the OpenTofu runtime ship none and need none.
// It also records in dir the provider mirror that carries the release's own
// manifest (stageReleaseProviderMirror), which ExecRunner hands the child.
func ReleaseExecutablesWithOpenTofu(
	proof releaseindex.VerifiedInstallation,
	dir string,
) (cli, server []byte, err error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil, errors.New("executor state: OpenTofu staging directory is required")
	}
	_, cli, server, err = inspectVerifiedReleaseExecutables(proof, dir)
	return cli, server, err
}

func inspectExecutorStateReleaseProof(
	proof releaseindex.VerifiedInstallation,
) (ExecutorStateRelease, []byte, error) {
	release, executable, _, err := inspectVerifiedReleaseExecutables(proof, "")
	return release, executable, err
}

func inspectVerifiedReleaseExecutables(
	proof releaseindex.VerifiedInstallation,
	openTofuDir string,
) (ExecutorStateRelease, []byte, []byte, error) {
	var verifiedRelease ExecutorStateRelease
	var verifiedExecutable, verifiedServer []byte
	err := proof.Inspect(func(
		receipt releaseindex.Receipt,
		asset releaseindex.Asset,
		archiveReader io.Reader,
	) error {
		if asset.Kit != receipt.Kit ||
			asset.Version != receipt.Version ||
			asset.Channel != receipt.Channel ||
			asset.Platform != receipt.Platform ||
			asset.Archive.SHA256 != receipt.ArchiveSHA256 ||
			asset.SBOM.SHA256 != receipt.SBOMSHA256 ||
			asset.Attestation.SHA256 != receipt.AttestationSHA256 {
			return errors.New("executor state: verified installed release proof is internally inconsistent")
		}
		release := ExecutorStateRelease{
			Kit: receipt.Kit, Version: receipt.Version, Channel: receipt.Channel, Platform: receipt.Platform,
			ArchiveSHA256:          executorStateReleaseDigest(asset.Archive.SHA256),
			SBOMSHA256:             executorStateReleaseDigest(asset.SBOM.SHA256),
			AttestationSHA256:      executorStateReleaseDigest(asset.Attestation.SHA256),
			TrustedRootSHA256:      executorStateReleaseDigest(receipt.TrustedRootSHA256),
			IndexSHA256:            executorStateReleaseDigest(receipt.IndexSHA256),
			IndexAttestationSHA256: executorStateReleaseDigest(receipt.IndexAttestationSHA256),
			AttestationIssuer:      asset.Attestation.Issuer,
			CertificateIdentity:    asset.Attestation.CertificateIdentity,
			AttestationSubject:     asset.Attestation.Subject, PredicateType: asset.Attestation.PredicateType,
		}
		if err := validateExecutorStateRelease(release); err != nil {
			return err
		}
		archiveExecutable, server, err := inspectVerifiedArchiveExecutables(archiveReader, asset.Archive.Name, asset.Archive.SHA256, release.Platform, openTofuDir, func(extractRoot string) error {
			return stageReleaseProviderMirror(extractRoot, openTofuDir, receipt)
		})
		if err != nil {
			return err
		}
		verifiedRelease = release
		verifiedExecutable = append([]byte(nil), archiveExecutable...)
		verifiedServer = server
		return nil
	})
	if err != nil {
		return ExecutorStateRelease{}, nil, nil, fmt.Errorf(
			"executor state: verified installed release proof: %w", err,
		)
	}
	return verifiedRelease, verifiedExecutable, verifiedServer, nil
}

// stageVerifiedReleaseOpenTofu copies the packaged OpenTofu of an extracted
// verified release, when it ships one, into dir as a new private executable.
func stageVerifiedReleaseOpenTofu(extractRoot, dir string, platform releaseindex.Platform) error {
	name := executorStateOpenTofuExecutablePath(platform)
	extracted := filepath.Join(extractRoot, name)
	if _, err := os.Lstat(extracted); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := copyPrivateExecutable(extracted, filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("executor state: stage verified release OpenTofu: %w", err)
	}
	return nil
}

// copyPrivateExecutable copies the regular file source to the new
// owner-only (0700) executable target.
func copyPrivateExecutable(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", filepath.Base(source))
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(output, input)
	if copyErr == nil && written != info.Size() {
		copyErr = io.ErrShortWrite
	}
	return errors.Join(copyErr, output.Close())
}

func executorStateOpenTofuExecutablePath(platform releaseindex.Platform) string {
	if platform.OS == "windows" {
		return "tofu.exe"
	}
	return "tofu"
}

func executorStateReleaseDigest(raw string) string {
	return "sha256:" + raw
}

func executorStateServerExecutablePath(platform releaseindex.Platform) string {
	if platform.OS == "windows" {
		return "stackkit-server.exe"
	}
	return "stackkit-server"
}

func executorStateExecutablePath(platform releaseindex.Platform) string {
	if platform.OS == "windows" {
		return "stackkit.exe"
	}
	return "stackkit"
}

// inspectVerifiedArchiveExecutables is shared by both opaque proof kinds. It
// parses the authenticated archive once and never constructs a public receipt
// for a private candidate.
func inspectVerifiedArchiveExecutables(archiveReader io.Reader, archiveName, archiveSHA256 string, platform releaseindex.Platform, openTofuDir string, stageMirror func(string) error) ([]byte, []byte, error) {
	tempRoot, err := os.MkdirTemp("", "stackkit-executor-state-release-")
	if err != nil {
		return nil, nil, fmt.Errorf("executor state: create release verification directory: %w", err)
	}
	defer os.RemoveAll(tempRoot)
	archivePath := filepath.Join(tempRoot, filepath.Base(archiveName))
	archiveFile, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("executor state: stage retained verified archive: %w", err)
	}
	digest := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(archiveFile, digest), archiveReader)
	syncErr := archiveFile.Sync()
	closeErr := archiveFile.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		return nil, nil, fmt.Errorf(
			"executor state: stage retained verified archive: %w",
			errors.Join(copyErr, syncErr, closeErr),
		)
	}
	if written <= 0 || hex.EncodeToString(digest.Sum(nil)) != archiveSHA256 {
		return nil, nil, errors.New("executor state: retained verified archive digest changed")
	}
	extractRoot := filepath.Join(tempRoot, "extract")
	if err := os.Mkdir(extractRoot, 0o700); err != nil {
		return nil, nil, err
	}
	if err := extractArchive(
		archivePath, archiveName, extractRoot, defaultMaxFiles, defaultMaxExtractBytes,
	); err != nil {
		return nil, nil, fmt.Errorf("executor state: extract verified installed release: %w", err)
	}
	archiveExecutable, err := os.ReadFile(filepath.Join(
		extractRoot, executorStateExecutablePath(platform),
	))
	if err != nil {
		return nil, nil, fmt.Errorf("executor state: read exact executable from verified release: %w", err)
	}
	server, err := os.ReadFile(filepath.Join(extractRoot, executorStateServerExecutablePath(platform)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("executor state: read stackkit-server from verified release: %w", err)
	}
	if openTofuDir != "" {
		if err := stageVerifiedReleaseOpenTofu(extractRoot, openTofuDir, platform); err != nil {
			return nil, nil, err
		}
		if err := stageMirror(extractRoot); err != nil {
			return nil, nil, err
		}
	}
	return append([]byte(nil), archiveExecutable...), server, nil
}
