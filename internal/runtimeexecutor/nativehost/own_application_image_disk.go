package nativehost

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/kombifyio/stackkits/contracts/ownapplication"
)

// importKept is what the import of an image leaves free on every disk it uses,
// for the other applications and the backup. A trial stops earlier, so a disk
// that held the trial of a document also takes its creation.
var importKept = trialSpace{trialFreeDisk, trialFreeFiles}

// importRoom admits the disk space the images of one application take. The
// engine finishes an import even when nobody waits for it any more, so an image
// that does not fit must never reach it.
type importRoom struct {
	runtime *OwnApplicationRuntime
	bundle  ownapplication.Bundle
	// beside is what the caller writes to the volumes of the engine next.
	beside uint64
	// engine are the disks the engine unpacks to, mounts the volume paths it
	// fills from an image, by image.
	engine trialDisks
	mounts map[string][]string
	// copied is what the volumes take from the images imported so far.
	copied trialSpace
}

// prepare asks the engine where it stores an image and which volumes exist. A
// volume that is already there keeps its content and gets no copy.
func (o *importRoom) prepare(ctx context.Context) error {
	if o.engine != nil {
		return nil
	}
	root, err := trialDocker(ctx, standaloneComposeDockerRootArgs...)
	if err != nil {
		return err
	}
	store, err := trialDocker(ctx, "info", "--format", "{{json .DriverStatus}}")
	if err != nil {
		return err
	}
	a := o.bundle.Application
	project := strings.TrimSuffix(ownApplicationNetworkName(a.WorkloadRef(), o.bundle.Installation.NodeRef), "_private")
	volumes, err := trialDocker(ctx, "volume", "ls", "--quiet", "--filter", "label=com.docker.compose.project="+project)
	if err != nil {
		return err
	}
	if strings.TrimSpace(volumes) == "" {
		o.mounts = trialMounts(o.bundle)
	}
	o.engine = trialDisks{strings.TrimSpace(root)}
	// The images of the containerd store are not below the root of Docker.
	if _, err = os.Stat("/var/lib/containerd"); err == nil && strings.Contains(store, "io.containerd.snapshotter") {
		o.engine = append(o.engine, "/var/lib/containerd")
	}
	return nil
}

// admitDownload refuses an image whose compressed layers alone are too much:
// the archive in the workspace and the copy the engine makes of it.
func (o *importRoom) admitDownload(compressed uint64) error {
	if err := o.admit(trialDisks{o.runtime.ops.workspaceRoot}, trialSpace{bytes: compressed}); err != nil {
		return err
	}
	return o.admit(o.engine, trialSpace{bytes: o.beside}.plus(trialSpace{bytes: compressed}.times(2)))
}

// admitImport measures the archive of one image and refuses it when the disks
// of the engine cannot hold what it makes of it.
func (o *importRoom) admitImport(ctx context.Context, archive io.ReadSeeker, manifest *v1.Manifest, compressed uint64, mounts []string) error {
	copied, err := measureTrialImage(ctx, archive, manifest, mounts, func(needed trialSpace) error {
		return o.admit(o.engine, needed.plus(o.copied).plus(trialSpace{bytes: compressed + o.beside}))
	})
	o.copied = o.copied.plus(copied)
	return err
}

func (o *importRoom) admit(disks trialDisks, needed trialSpace) error {
	short := disks.shortage(importKept, needed)
	if short == nil {
		return nil
	}
	return &ImageRefusal{Code: ImageRefusalDisk, Err: fmt.Errorf("the image does not fit: it needs at least %d %s on %s, which has %d, and %d have to stay free for the other applications and the backup; free some space first", short.needed, short.unit, short.disk, short.free, short.kept)}
}

// storedImage finds an approved image the engine already holds. identity is set
// when StackKits imported it before; stored alone means that only its name is
// missing, so an import adds no layer.
func storedImage(ctx context.Context, imported, configuration, resolved string, approved *v1.ConfigFile) (identity string, stored bool) {
	for _, reference := range []string{imported, configuration, resolved} {
		inspected, err := ownDocker(ctx, "image", "inspect", reference).Output()
		if err != nil {
			continue
		}
		id, err := loadedImageIdentity(inspected, approved)
		if err != nil {
			continue
		}
		if reference == imported {
			return id, true
		}
		return "", true
	}
	return "", false
}

// importArchive is a private file in the workspace. It has no name any more
// when it is used, so that also a killed command leaves nothing behind.
func (r *OwnApplicationRuntime) importArchive() (*os.File, error) {
	directory := r.imports
	if directory == "" {
		directory = r.ops.workspaceRoot
	}
	archive, err := os.CreateTemp(directory, ".stackkit-own-image-*.tar")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(archive.Name()); err != nil {
		_ = archive.Close()
		return nil, err
	}
	return archive, nil
}
