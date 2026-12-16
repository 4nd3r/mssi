// Build metadata: commit and date injected with -ldflags -X at build time.

package main

import "fmt"

var (
	buildCommit = "unknown"
	buildDate   = "unknown"
)

// buildInfo is the startup line shown on stderr and in the control slot.
func buildInfo() string {
	return fmt.Sprintf("%s built from %s on %s", appName, buildCommit, buildDate)
}
