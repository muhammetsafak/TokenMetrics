package update

import (
	"errors"
	"testing"
)

func mustParse(t *testing.T, tag string) Version {
	t.Helper()
	v, err := ParseVersion(tag)
	if err != nil {
		t.Fatalf("ParseVersion(%q): %v", tag, err)
	}
	return v
}

func TestParseVersionValid(t *testing.T) {
	for tag, want := range map[string]string{
		"v1.2.3":          "v1.2.3",
		"v0.0.0":          "v0.0.0",
		"v10.20.30":       "v10.20.30",
		"v1.0.0-rc.1":     "v1.0.0-rc.1",
		"v1.0.0-beta-2.x": "v1.0.0-beta-2.x",
		"v1.0.0-0.3.7":    "v1.0.0-0.3.7",
	} {
		if got := mustParse(t, tag).String(); got != want {
			t.Errorf("%q: String() = %q, want %q", tag, got, want)
		}
	}
}

func TestParseVersionInvalid(t *testing.T) {
	for _, tag := range []string{
		"", "1.2.3", "v1.2", "v1.2.3.4", "v1.2.x", "v-1.2.3", "v1.2.3-", "v1.2.3-rc..1",
		"v1.2.3-.rc", "v1.2.3+build", "v1.2.3-rc_1", "latest", "dev", "V1.2.3", " v1.2.3",
		"v99999999999999999999.0.0",
	} {
		if _, err := ParseVersion(tag); !errors.Is(err, ErrInvalidVersion) {
			t.Errorf("ParseVersion(%q) err = %v, want ErrInvalidVersion", tag, err)
		}
	}
}

func TestParseCurrent(t *testing.T) {
	for _, s := range []string{"dev", ""} {
		if _, err := ParseCurrent(s); !errors.Is(err, ErrDevBuild) {
			t.Errorf("ParseCurrent(%q) err = %v, want ErrDevBuild", s, err)
		}
	}
	if _, err := ParseCurrent("garbage"); !errors.Is(err, ErrInvalidVersion) {
		t.Errorf("ParseCurrent(garbage) err = %v, want ErrInvalidVersion", err)
	}
	if _, err := ParseCurrent("v1.0.0"); err != nil {
		t.Errorf("ParseCurrent(v1.0.0): %v", err)
	}
}

func TestCompare(t *testing.T) {
	// Each entry is strictly lower than the next (SemVer 2.0 section 11 chain
	// plus the cases the updater cares about).
	ordered := []string{
		"v0.9.9",
		"v1.0.0-alpha",
		"v1.0.0-alpha.1",
		"v1.0.0-alpha.beta",
		"v1.0.0-beta",
		"v1.0.0-beta.2",
		"v1.0.0-beta.11",
		"v1.0.0-rc.1",
		"v1.0.0-rc.2",
		"v1.0.0-rc.10",
		"v1.0.0",
		"v1.0.1",
		"v1.1.0",
		"v2.0.0",
		"v10.0.0",
	}
	for i := range ordered {
		for j := range ordered {
			a, b := mustParse(t, ordered[i]), mustParse(t, ordered[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.Compare(b); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}

func TestCompareEdgeCases(t *testing.T) {
	// rc.2 < rc.10: numeric, not lexical.
	if mustParse(t, "v1.0.0-rc.2").Compare(mustParse(t, "v1.0.0-rc.10")) >= 0 {
		t.Error("rc.2 should be lower than rc.10")
	}
	// Very long numeric identifiers must not overflow.
	a := mustParse(t, "v1.0.0-rc.99999999999999999999999")
	b := mustParse(t, "v1.0.0-rc.100000000000000000000000")
	if a.Compare(b) >= 0 {
		t.Error("long numeric identifiers compared wrongly")
	}
	// Leading zeros do not change numeric value.
	if mustParse(t, "v1.0.0-rc.01").Compare(mustParse(t, "v1.0.0-rc.1")) != 0 {
		t.Error("rc.01 should equal rc.1")
	}
	// A pre-release is lower than its stable version.
	if !mustParse(t, "v1.0.0-rc.1").IsPrerelease() || mustParse(t, "v1.0.0").IsPrerelease() {
		t.Error("IsPrerelease wrong")
	}
}
