//go:build !linux

package localbackupruntime

func diskMatch([]string, string) string  { return IndependenceUnknown }
func driveMatch([]string, string) string { return IndependenceUnknown }
