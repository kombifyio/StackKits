package commands

import "os"

// firstEnv returns the first non-empty value among the given environment
// variables. It moved here when the platform-app deployment path it used to
// live beside was removed with the retired OpenTofu Apply body.
func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}
