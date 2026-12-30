// Package buildinfo exposes build metadata injected at link time.
//
// Values are populated by the build pipeline, e.g.:
//
//	go build -ldflags "-X bfe/grafana-gateway/internal/buildinfo.Version=1.2.3"
package buildinfo

import "fmt"

// Injected at link time; the defaults are what you get from a plain `go build`.
var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

// String returns a human readable "version (commit, date)" summary.
func String() string {
	return fmt.Sprintf("%s (%s, %s)", Version, Commit, Date)
}
