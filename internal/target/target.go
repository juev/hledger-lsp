// Package target identifies the hledger release line whose behaviour the
// server follows. It is resolved from the configured hledger binary, never
// from a user setting.
package target

import (
	"strconv"
	"strings"
)

// Target is a supported hledger release line.
type Target uint8

const (
	// V1 is hledger 1.x, including the 1.52.4 fallback used when the binary
	// cannot be probed.
	V1 Target = iota
	// V2 is hledger 2.x and newer.
	V2
)

// FromVersion maps the version reported by `hledger --version` to its release
// line. Preview 1.99.x releases keep the 1.x target: their semantics are not
// the released 2.0 behaviour. An empty or unparsable version is the 1.x
// fallback.
func FromVersion(version string) Target {
	version = strings.TrimSpace(version)
	if version == "" {
		return V1
	}
	majorText, _, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(majorText)
	if err != nil {
		return V1
	}
	if major >= 2 {
		return V2
	}
	return V1
}

// String returns the release line as written in diagnostics and logs.
func (t Target) String() string {
	if t == V2 {
		return "2"
	}
	return "1"
}
