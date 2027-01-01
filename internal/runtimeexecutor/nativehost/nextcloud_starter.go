package nativehost

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/startercontent"
)

// nextcloudStarterDirectory is what Nextcloud copies into the files of a person
// who signs in for the first time. It lies in Nextcloud's data, so a backup holds
// it and an update of Nextcloud leaves it alone.
const nextcloudStarterDirectory = "/var/www/html/data/stackkit-start"

// OfferStarterFolder adds the collection to what a new person finds in their
// files, next to Nextcloud's own examples. Somebody who chose another start
// folder for this Nextcloud, or none, keeps it.
func (h *StandaloneComposeNextcloud) OfferStarterFolder(ctx context.Context, content startercontent.Collection) error {
	const unset = "stackkit-unset"
	current, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:system:get", "--default-value="+unset, "skeletondirectory")
	if err != nil {
		return errors.New("Nextcloud did not say which start folder it uses")
	}
	if folder := strings.TrimSpace(string(current)); folder != unset && folder != nextcloudStarterDirectory {
		return nil
	}
	archive, err := starterArchive(content)
	if err != nil {
		return err
	}
	if _, err := h.execWWWData(ctx, bytes.NewReader(archive), "sh", "-ec",
		`rm -rf "$1.new"; mkdir "$1.new"; cp -R /var/www/html/core/skeleton/. "$1.new"; tar -xf - -C "$1.new"; rm -rf "$1"; mv "$1.new" "$1"`, "sh", nextcloudStarterDirectory); err != nil {
		return fmt.Errorf("store the start folder in Nextcloud: %w", err)
	}
	if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:system:set", "skeletondirectory", "--value="+nextcloudStarterDirectory); err != nil {
		return fmt.Errorf("name the start folder in Nextcloud: %w", err)
	}
	return nil
}

func starterArchive(content startercontent.Collection) ([]byte, error) {
	var out bytes.Buffer
	archive := tar.NewWriter(&out)
	if err := archive.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: content.Name + "/", Mode: 0o750}); err != nil {
		return nil, err
	}
	for _, file := range content.Files {
		if err := archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: content.Name + "/" + file.Name, Mode: 0o640, Size: int64(len(file.Content))}); err != nil {
			return nil, err
		}
		if _, err := archive.Write(file.Content); err != nil {
			return nil, err
		}
	}
	// Closing writes the end of the archive, so the bytes are read after it.
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
