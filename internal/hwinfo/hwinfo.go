// Package hwinfo reports the worker's build version. It carries the same
// Version variable as lightchain-worker's hwinfo, so both are stamped by the
// same -ldflags path.
package hwinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// Version is the release version, set at build time:
//
//	go build -ldflags "-X github.com/lightchain/worker/internal/hwinfo.Version=v0.1.0-beta.2"
//
// make release sets it. Left empty, WorkerVersion falls back to the VCS
// revision of the build.
var Version = ""

// WorkerVersion returns the release version, or "dev+<revision>" for an
// unversioned build, or "dev" when no build information is available.
func WorkerVersion() string {
	if Version != "" {
		return Version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if dirty {
		rev += "-dirty"
	}
	return "dev+" + rev
}

// Status is the release's maturity and the network it is proven on, printed
// with the version and in the usage text. Empty for a general release.
const Status = "BETA (testnet)"

// Build is the running build on one line, for `lightchain-worker version`,
// e.g. "lightchain-worker v1.2.3 (go1.26.0, linux/amd64) BETA (testnet)".
func Build() string {
	b := fmt.Sprintf("lightchain-worker %s (%s, %s/%s)", WorkerVersion(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
	if Status != "" {
		b += " " + Status
	}
	return b
}
