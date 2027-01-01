//go:build publisher

package catalogcmd

// module_raise_model.go keeps the offline model of Full Local usable with a
// raised Ollama. The daemon rewrites the weights while it imports them and an
// offline home compares the result with a fixed hash, so the hash belongs to
// the Ollama version. This command imports the reviewed model once with the
// catalog's Ollama and records what comes out.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/spf13/cobra"
)

const (
	offlineModelSource = "internal/architecturev2renderer/private_ai_model_packs.go"
	// The module states the same hash in the import command of an offline home.
	offlineModelModule = "modules/ollama/module.cue"
)

var moduleModelImportRoot string

var moduleModelImportCmd = &cobra.Command{
	Use:   "model-import",
	Short: "Record what the catalog's Ollama makes of the offline model",
	Long: "Take the ollama program out of the catalog's image, import the reviewed model with it\n" +
		"and write the resulting weight hash next to the image digest. Without a newer Ollama\n" +
		"there is nothing to do. Needs about 3 GB of temporary space.",
	Args: cobra.NoArgs,
	RunE: runModuleModelImport,
}

func init() {
	moduleModelImportCmd.Flags().StringVar(&moduleModelImportRoot, "root", ".", "StackKits source root")
	moduleCmd.AddCommand(moduleModelImportCmd)
}

// offlineModel matches one entry of privateAIOfflineManifestDigests.
var offlineModel = regexp.MustCompile(`(?s)"([a-z0-9.-]+):([a-z0-9.-]+)": \{\s+Manifest: "[0-9a-f]{64}",\s+Weights:\s+"([0-9a-f]{64})",.*?ImportedWeights: "([0-9a-f]{64})",\s+ImporterImage:\s+"(sha256:[0-9a-f]{64})",`)

var terminalControl = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func runModuleModelImport(cmd *cobra.Command, _ []string) error {
	path := filepath.Join(moduleModelImportRoot, offlineModelSource)
	// #nosec G304 -- One fixed source below the selected root.
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	modulePath := filepath.Join(moduleModelImportRoot, offlineModelModule)
	// #nosec G304 -- One fixed source below the selected root.
	module, err := os.ReadFile(modulePath)
	if err != nil {
		return err
	}
	moduleAfter := slices.Clone(module)
	models := offlineModel.FindAllSubmatchIndex(source, -1)
	if len(models) == 0 {
		return fmt.Errorf("%s names no offline model", offlineModelSource)
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 20*time.Minute)
	defer cancel()
	program := ""
	after := slices.Clone(source)
	for _, at := range slices.Backward(models) {
		part := func(i int) string { return string(source[at[2*i]:at[2*i+1]]) }
		stated := []byte(`"` + part(1) + ":" + part(2) + `", "sha256-` + part(4) + `"`)
		if bytes.Count(module, stated) != 1 {
			return fmt.Errorf("%s does not state the recorded weights of %s:%s once", offlineModelModule, part(1), part(2))
		}
		if part(5) == architecturev2renderer.OllamaImageDigest {
			continue
		}
		if program == "" {
			directory, err := os.MkdirTemp("", "model-import-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(directory)
			if program, err = ollamaRuntime(ctx, architecturev2renderer.OllamaImageRef, architecturev2renderer.OllamaImageDigest, directory); err != nil {
				return err
			}
		}
		imported, err := importedWeights(ctx, program, part(1), part(2), part(3))
		if err != nil {
			return fmt.Errorf("import %s:%s with %s: %w", part(1), part(2), architecturev2renderer.OllamaImageRef, err)
		}
		output.Info("%s:%s imported weights %s", part(1), part(2), imported)
		moduleAfter = bytes.Replace(moduleAfter, stated, []byte(`"`+part(1)+":"+part(2)+`", "sha256-`+imported+`"`), 1)
		after = slices.Replace(after, at[10], at[11], []byte(architecturev2renderer.OllamaImageDigest)...)
		after = slices.Replace(after, at[8], at[9], []byte(imported)...)
	}
	if bytes.Equal(source, after) {
		output.Success("The offline model is recorded for the catalog's Ollama")
		return nil
	}
	moduleUpdate := imageUpdate{path: modulePath, before: module, after: moduleAfter}
	if err := moduleUpdate.publish(); err != nil {
		return err
	}
	// One raised file alone would let an offline home expect another hash.
	if err := (imageUpdate{path: path, before: source, after: after}).publish(); err != nil {
		return errors.Join(err, moduleUpdate.rollback())
	}
	return nil
}

// ollamaRuntime copies the ollama program of an image and its libraries to
// directory and returns it. The importer calls helper programs among the libraries and skips
// their work silently when one is missing, so they belong to the result; the
// graphics variants do not and would need several gigabytes.
func ollamaRuntime(ctx context.Context, ref, digest, directory string) (string, error) {
	tag, err := name.NewTag(ref)
	if err != nil {
		return "", err
	}
	image, err := remote.Image(tag.Context().Digest(digest), remote.WithContext(ctx), remote.WithPlatform(v1.Platform{OS: "linux", Architecture: runtime.GOARCH}))
	if err != nil {
		return "", registryError(err)
	}
	layers, err := image.Layers()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, layer := range layers {
		if err := copyRuntime(layer, root); err != nil {
			return "", err
		}
	}
	for _, needed := range []string{"bin/ollama", "lib/ollama"} {
		if _, err := root.Stat(needed); err != nil {
			return "", fmt.Errorf("%s holds no %s", ref, needed)
		}
	}
	return directory, nil
}

var graphicsRuntime = regexp.MustCompile(`^lib/ollama/(cuda|rocm|vulkan|mlx|jetpack)`)

func copyRuntime(layer v1.Layer, root *os.Root) error {
	content, err := layer.Uncompressed()
	if err != nil {
		return err
	}
	defer content.Close()
	archive := tar.NewReader(content)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(header.Name, "./"), "/"), "usr/")
		if target != "bin/ollama" && !strings.HasPrefix(target, "lib/ollama/") || graphicsRuntime.MatchString(target) {
			continue
		}
		if err := root.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeSymlink:
			err = root.Symlink(header.Linkname, target)
		case tar.TypeReg:
			var file *os.File
			if file, err = root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o700); err != nil {
				return err
			}
			_, err = io.CopyN(file, archive, header.Size)
			err = errors.Join(err, file.Close())
		}
		if err != nil {
			return err
		}
	}
}

// importHost is the container the import runs in. A new upstream program gets
// no network, no credentials and nothing of this checkout.
const importHost = "docker.io/library/ubuntu:24.04"

const importScript = `ollama serve >/dev/null 2>&1 &
for try in $(seq 60); do ollama list >/dev/null 2>&1 && break; sleep 1; done
ollama create "$1" -f /import/Modelfile >&2 && ollama show --modelfile "$1"`

// importedWeights runs the import of an offline home: a fresh daemon creates
// the model from the reviewed file and names the weights it stored.
func importedWeights(ctx context.Context, runtimeDirectory, repository, tag, weights string) (string, error) {
	directory, err := os.MkdirTemp("", "model-weights-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(directory)
	if err := downloadHashed(ctx, "https://registry.ollama.ai/v2/library/"+repository+"/blobs/sha256:"+weights, filepath.Join(directory, "sha256-"+weights), weights); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(directory, "Modelfile"), []byte("FROM /import/sha256-"+weights+"\n"), 0o600); err != nil {
		return "", err
	}
	// #nosec G204 -- Fixed program and script; the names come from our own source.
	command := exec.CommandContext(ctx, "podman", "run", "--rm", "--network=none", "--cap-drop=all", "--security-opt=no-new-privileges",
		"--volume="+runtimeDirectory+":/runtime:ro", "--volume="+directory+":/import:ro",
		"--env=PATH=/runtime/bin:/usr/bin:/bin", "--env=HOME=/tmp", "--env=OLLAMA_MODELS=/tmp/models",
		importHost, "sh", "-c", importScript, "import", repository+":"+tag)
	shown, err := command.Output()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		// The progress display comes first, the reason last.
		lines := strings.FieldsFunc(terminalControl.ReplaceAllString(string(failed.Stderr), "\n"), func(r rune) bool { return r == '\n' || r == '\r' })
		return "", fmt.Errorf("import: %s", lines[max(0, len(lines)-1):])
	}
	if err != nil {
		return "", err
	}
	stored := regexp.MustCompile(`(?m)^FROM .*sha256-([0-9a-f]{64})\s*$`).FindSubmatch(shown)
	if stored == nil {
		return "", errors.New("the imported model names no weights")
	}
	return string(stored[1]), nil
}

func downloadHashed(ctx context.Context, address, target, want string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("model weights: HTTP %d", response.StatusCode)
	}
	// #nosec G304 -- A file in our own temporary directory.
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, hash), response.Body)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != want {
		return errors.New("model weights differ from the reviewed hash")
	}
	return nil
}
