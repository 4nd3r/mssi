// Build metadata: commit injected with -ldflags -X at build time.

package main

var buildCommit = "unknown"

// buildInfo is the startup message shown on stderr and in the control slot.
func buildInfo() string {
	return "built from " + buildCommit
}
