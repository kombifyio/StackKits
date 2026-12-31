//go:build publisher

package catalogcmd

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Many applications start with a command of ours that ends in the publisher's
// own program. When a new version moves that program, the catalog still
// generates and the application never starts. So every file our command names
// and the installed image has must exist in the new one. The publisher's own
// start says nothing about it: LiteLLM moved a program and kept its start.

var (
	// startFile finds what may be a file of the image in a command.
	startFile = regexp.MustCompile(`[A-Za-z0-9_./@+-]*/[A-Za-z0-9_./@+-]+`)
	// Every base has a shell; it is not worth reading a whole image.
	startShell = regexp.MustCompile(`^(usr/)?bin/(sh|ash|bash)$|^dev/`)
)

// catalogStarts reads the commands StackKits sets itself, by "image:tag".
func catalogStarts(root string) (map[string]string, error) {
	// #nosec G304 -- The generated catalog below the selected root.
	data, err := os.ReadFile(filepath.Join(root, "internal/architecturev2/authority_bundle/catalog.json"))
	if err != nil {
		return nil, err
	}
	var catalog any
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, err
	}
	starts := map[string]string{}
	var walk func(value any)
	walk = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				walk(item)
			}
		case map[string]any:
			ref, _ := value["image"].(string)
			if image, ok := value["image"].(map[string]any); ok {
				ref, _ = image["ref"].(string)
			}
			for _, key := range []string{"entrypoint", "command"} {
				if words, ok := value[key].([]any); ok && ref != "" {
					starts[ref] += "\n" + strings.Trim(fmt.Sprintln(words...), "\n")
				}
			}
			for _, item := range value {
				walk(item)
			}
		}
	}
	walk(catalog)
	return starts, nil
}

// lostStart names the files our start needs that the installed image has and
// the new one no longer has.
func lostStart(ctx context.Context, repository name.Repository, installed, candidate, start string) (string, error) {
	if start == "" || installed == "" || installed == candidate {
		return "", nil
	}
	was, err := remote.Image(repository.Digest(installed), remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if isMissing(err) {
		return "", nil // the installed image is gone; there is nothing to compare
	}
	if err != nil {
		return "", registryError(err)
	}
	config, err := was.ConfigFile()
	if err != nil {
		return "", registryError(err)
	}
	var files []string
	for _, file := range startFile.FindAllString(start, -1) {
		if !strings.HasPrefix(file, "/") {
			file = path.Join("/", config.Config.WorkingDir, file)
		}
		if file = strings.TrimPrefix(path.Clean(file), "/"); !startShell.MatchString(file) && !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	if len(files) == 0 {
		return "", nil
	}
	is, err := remote.Image(repository.Digest(candidate), remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		return "", registryError(err)
	}
	before, err := imageFiles(was, files)
	if err != nil || len(before) == 0 {
		return "", err
	}
	after, err := imageFiles(is, before)
	if err != nil {
		return "", err
	}
	var lost []string
	for _, file := range before {
		if !slices.Contains(after, file) {
			lost = append(lost, "/"+file)
		}
	}
	return strings.Join(lost, ", "), nil
}

// imageFiles returns those of the wanted files the image holds. It reads the
// layers as a stream and stores nothing.
func imageFiles(image v1.Image, wanted []string) ([]string, error) {
	layers, err := image.Layers()
	if err != nil {
		return nil, err
	}
	present := map[string]bool{}
	for _, layer := range layers {
		if err := layerFiles(layer, wanted, present); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(slices.Clone(wanted), func(file string) bool { return !present[file] }), nil
}

func layerFiles(layer v1.Layer, wanted []string, present map[string]bool) error {
	content, err := layer.Uncompressed()
	if err != nil {
		return err
	}
	defer content.Close()
	added := map[string]bool{}
	archive := tar.NewReader(content)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entry := strings.TrimPrefix(path.Clean("/"+header.Name), "/")
		directory, base := path.Split(entry)
		removed, whiteout := strings.CutPrefix(base, ".wh.")
		for _, file := range wanted {
			switch {
			case file == entry && header.Typeflag != tar.TypeDir:
				added[file] = true
			case !whiteout:
			case base == ".wh..wh..opq" && strings.HasPrefix(file, directory), file == directory+removed, strings.HasPrefix(file, directory+removed+"/"):
				present[file] = false
			}
		}
	}
	for file := range added {
		present[file] = true
	}
	return nil
}
