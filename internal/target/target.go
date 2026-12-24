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
	// V2 is hledger 2.0, before the 2.0.1 grammar fix that rejects fixated
	// costs.
	V2
	// V201 is hledger 2.0.1 and newer, including later 2.x releases.
	V201
)

// IsV2 reports whether the target follows the hledger 2 release line. V201
// keeps the general hledger 2 behaviour and adds the 2.0.1 changes on top.
func (t Target) IsV2() bool {
	return t == V2 || t == V201
}

// FromVersion maps the version reported by `hledger --version` to its release
// line. Preview 1.99.x releases keep the 1.x target: their semantics are not
// the released 2.0 behaviour. An empty or unparsable version is the 1.x
// fallback.
func FromVersion(version string) Target {
	version = strings.TrimSpace(version)
	if version == "" {
		return V1
	}
	parts := strings.Split(version, ".")
	major, ok := leadingInt(parts[0])
	if !ok {
		return V1
	}
	if major < 2 {
		return V1
	}
	if major > 2 {
		return V201
	}
	minor := 0
	if len(parts) > 1 {
		n, ok := leadingInt(parts[1])
		if !ok {
			return V2
		}
		minor = n
	}
	if minor > 0 {
		return V201
	}
	if len(parts) < 3 {
		return V2
	}
	patch, ok := leadingInt(parts[2])
	if !ok {
		return V2
	}
	if patch >= 1 {
		return V201
	}
	return V2
}

func leadingInt(text string) (int, bool) {
	end := 0
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	value, err := strconv.Atoi(text[:end])
	if err != nil {
		return 0, false
	}
	return value, true
}

// String returns the release line as written in diagnostics and logs.
func (t Target) String() string {
	switch t {
	case V2:
		return "2"
	case V201:
		return "2.0.1"
	default:
		return "1"
	}
}
