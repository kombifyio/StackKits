//go:build !windows

package main

import "os"

func atomicReplaceProjectedSource(source, target string) error {
	return os.Rename(source, target) // #nosec G703 -- its only caller passes the temp file CreateTemp made and the target from guardedRepositoryPath (repository-contained)
}
