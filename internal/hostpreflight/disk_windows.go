//go:build windows

package hostpreflight

// FreeBytes is unavailable on Windows. Apply targets are Linux hosts; the CLI
// runs on Windows only for authoring, where a container-storage measurement
// would describe the wrong machine. Reporting it unobserved keeps the report
// honest instead of measuring something irrelevant.
func FreeBytes(string) (uint64, bool) { return 0, false }

// FreeFiles is unavailable on Windows for the same reason.
func FreeFiles(string) (uint64, bool) { return 0, false }
