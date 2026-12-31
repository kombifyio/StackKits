package commands

import "os"

// A home server never runs on Windows, so no paired host asks there.
func ownedByThisAccount(os.FileInfo) bool { return false }
