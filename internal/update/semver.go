package update

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Version-related sentinel errors.
var (
	// ErrDevBuild means the running build has no release version ("dev" or
	// empty), so it cannot be compared with a release.
	ErrDevBuild = errors.New("update: development build has no comparable version")
	// ErrInvalidVersion means a version string is not vMAJOR.MINOR.PATCH[-prerelease].
	ErrInvalidVersion = errors.New("update: invalid version")
)

// Version is a parsed release version: vMAJOR.MINOR.PATCH[-prerelease], the
// same shape the release workflow accepts. Build metadata ("+...") is not part
// of the release tag format and is rejected.
//
// Like the release workflow's tag regex, parsing is deliberately lenient about
// leading zeros ("v1.02.3", "rc.01"), which SemVer 2.0 forbids: a tag the
// workflow can publish must stay parseable. Numbers compare by value, so
// "rc.01" and "rc.1" have equal precedence; match tags by their exact string
// when identity matters.
type Version struct {
	Major, Minor, Patch uint64
	// Pre holds the dot-separated pre-release identifiers, nil for a stable
	// version.
	Pre []string
}

// ParseVersion parses a release tag such as "v1.2.3" or "v1.2.3-rc.1".
func ParseVersion(tag string) (Version, error) {
	invalid := func() (Version, error) {
		return Version{}, fmt.Errorf("%w: %q", ErrInvalidVersion, tag)
	}
	rest, ok := strings.CutPrefix(tag, "v")
	if !ok {
		return invalid()
	}
	core, pre, hasPre := strings.Cut(rest, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return invalid()
	}
	var nums [3]uint64
	for i, p := range parts {
		if !isDigits(p) {
			return invalid()
		}
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return invalid()
		}
		nums[i] = n
	}
	v := Version{Major: nums[0], Minor: nums[1], Patch: nums[2]}
	if hasPre {
		ids := strings.Split(pre, ".")
		for _, id := range ids {
			if id == "" || !isIdentifier(id) {
				return invalid()
			}
		}
		v.Pre = ids
	}
	return v, nil
}

// ParseCurrent parses the version of the running build. "dev" (the default of
// a local build) and the empty string yield ErrDevBuild.
func ParseCurrent(version string) (Version, error) {
	if version == "" || version == "dev" {
		return Version{}, ErrDevBuild
	}
	return ParseVersion(version)
}

// IsPrerelease reports whether v carries a pre-release suffix.
func (v Version) IsPrerelease() bool { return len(v.Pre) > 0 }

// String returns the canonical tag form, e.g. "v1.2.3-rc.1".
func (v Version) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
	if len(v.Pre) > 0 {
		s += "-" + strings.Join(v.Pre, ".")
	}
	return s
}

// Compare returns -1, 0 or +1 following SemVer 2.0 precedence: a pre-release
// is lower than the stable version it precedes, numeric identifiers compare
// numerically and are lower than alphanumeric ones, and a longer identifier
// list wins when all shared identifiers are equal.
func (v Version) Compare(o Version) int {
	if c := cmpUint(v.Major, o.Major); c != 0 {
		return c
	}
	if c := cmpUint(v.Minor, o.Minor); c != 0 {
		return c
	}
	if c := cmpUint(v.Patch, o.Patch); c != 0 {
		return c
	}
	switch {
	case len(v.Pre) == 0 && len(o.Pre) == 0:
		return 0
	case len(v.Pre) == 0:
		return 1
	case len(o.Pre) == 0:
		return -1
	}
	for i := 0; i < len(v.Pre) && i < len(o.Pre); i++ {
		if c := cmpIdentifier(v.Pre[i], o.Pre[i]); c != 0 {
			return c
		}
	}
	return cmpUint(uint64(len(v.Pre)), uint64(len(o.Pre)))
}

func cmpUint(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// cmpIdentifier compares two pre-release identifiers. Numeric identifiers are
// compared by value without parsing, so arbitrarily long digit strings cannot
// overflow.
func cmpIdentifier(a, b string) int {
	aNum, bNum := isDigits(a), isDigits(b)
	switch {
	case aNum && bNum:
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if c := cmpUint(uint64(len(a)), uint64(len(b))); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	case aNum:
		return -1
	case bNum:
		return 1
	}
	return strings.Compare(a, b)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isIdentifier(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-') {
			return false
		}
	}
	return true
}
