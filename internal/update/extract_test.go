package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// entry describes one archive member for the test builders.
type entry struct {
	name string
	body string
	mode fs.FileMode // permission bits; 0 means 0644 (0755 for dirs)
	dir  bool
	link string // non-empty: a symlink to this target
	typ  byte   // tar only: raw type flag override (hard links etc.)
}

func buildZip(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		perm := e.mode
		switch {
		case e.dir:
			if perm == 0 {
				perm = 0o755
			}
			h.SetMode(fs.ModeDir | perm)
			if !strings.HasSuffix(h.Name, "/") {
				h.Name += "/"
			}
		case e.link != "":
			h.SetMode(fs.ModeSymlink | 0o777)
		default:
			if perm == 0 {
				perm = 0o644
			}
			h.SetMode(perm)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		body := e.body
		if e.link != "" {
			body = e.link
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func buildTarGz(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		perm := int64(e.mode)
		h := &tar.Header{Name: e.name, Mode: perm, Typeflag: tar.TypeReg}
		switch {
		case e.typ != 0:
			h.Typeflag = e.typ
			h.Linkname = e.link
			h.Mode = 0o644
		case e.dir:
			h.Typeflag = tar.TypeDir
			if perm == 0 {
				h.Mode = 0o755
			}
		case e.link != "":
			h.Typeflag = tar.TypeSymlink
			h.Linkname = e.link
			h.Mode = 0o777
		default:
			h.Size = int64(len(e.body))
			if perm == 0 {
				h.Mode = 0o644
			}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type builder struct {
	name  string
	build func(*testing.T, []entry) string
}

var builders = []builder{{"zip", buildZip}, {"tar.gz", buildTarGz}}

func skipIfNoUnixSemantics(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks and permission bits are not portable to Windows")
	}
}

// parentDirOf returns a fresh directory with a child "dest" path, so escape
// attempts can be detected next to it.
func destInSandbox(t *testing.T) (parent, dest string) {
	t.Helper()
	parent = t.TempDir()
	return parent, filepath.Join(parent, "dest")
}

func assertNothingOutside(t *testing.T, parent string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "dest" {
			t.Errorf("unexpected file outside the target: %s", e.Name())
		}
	}
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("target not cleaned up after failure: %v", entries)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExtractBasic(t *testing.T) {
	for _, b := range builders {
		t.Run(b.name, func(t *testing.T) {
			archive := b.build(t, []entry{
				{name: "./", dir: true},
				{name: "tokenmetrics", body: "binary", mode: 0o755},
				{name: "docs/", dir: true},
				{name: "docs/readme.txt", body: "hello"},
				{name: "implicit/dir/file.txt", body: "deep"},
			})
			_, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{}); err != nil {
				t.Fatal(err)
			}
			if readFile(t, filepath.Join(dest, "docs", "readme.txt")) != "hello" ||
				readFile(t, filepath.Join(dest, "implicit", "dir", "file.txt")) != "deep" ||
				readFile(t, filepath.Join(dest, "tokenmetrics")) != "binary" {
				t.Error("content mismatch")
			}
			if runtime.GOOS != "windows" {
				info, _ := os.Stat(filepath.Join(dest, "tokenmetrics"))
				if info.Mode().Perm() != 0o755 {
					t.Errorf("execute bit lost: %v", info.Mode())
				}
			}
		})
	}
}

func TestExtractIntoExistingEmptyDirAndNonEmpty(t *testing.T) {
	archive := buildZip(t, []entry{{name: "f", body: "x"}})
	empty := t.TempDir()
	if err := Extract(archive, empty, Limits{}); err != nil {
		t.Fatalf("empty dir: %v", err)
	}
	if err := Extract(archive, empty, Limits{}); !errors.Is(err, ErrDestNotEmpty) {
		t.Fatalf("non-empty dir: err = %v, want ErrDestNotEmpty", err)
	}
	if readFile(t, filepath.Join(empty, "f")) != "x" {
		t.Error("a refused extraction must not touch the existing contents")
	}
	file := filepath.Join(t.TempDir(), "plain")
	os.WriteFile(file, nil, 0o600)
	if err := Extract(archive, file, Limits{}); !errors.Is(err, ErrDestNotEmpty) {
		t.Fatalf("file target: err = %v, want ErrDestNotEmpty", err)
	}
}

func TestExtractUnsupportedType(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.rar")
	os.WriteFile(p, []byte("x"), 0o600)
	if err := Extract(p, filepath.Join(t.TempDir(), "d"), Limits{}); !errors.Is(err, ErrUnsupportedArchive) {
		t.Fatalf("err = %v, want ErrUnsupportedArchive", err)
	}
}

func TestExtractRejectsPathTraversal(t *testing.T) {
	names := []string{
		"../evil",
		"a/../../evil",
		"/abs-evil",
		"/etc/evil",
		`..\evil`,
		`sub\..\..\evil`,
	}
	for _, b := range builders {
		for _, name := range names {
			t.Run(b.name+"/"+name, func(t *testing.T) {
				archive := b.build(t, []entry{
					{name: "ok.txt", body: "fine"},
					{name: name, body: "pwned"},
				})
				parent, dest := destInSandbox(t)
				err := Extract(archive, dest, Limits{})
				if !errors.Is(err, ErrUnsafePath) {
					t.Fatalf("err = %v, want ErrUnsafePath", err)
				}
				assertNothingOutside(t, parent)
				assertEmptyDir(t, dest)
			})
		}
	}
}

func TestExtractRejectsTraversalDirectoryEntry(t *testing.T) {
	for _, b := range builders {
		t.Run(b.name, func(t *testing.T) {
			archive := b.build(t, []entry{{name: "../evil-dir/", dir: true}})
			parent, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{}); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("err = %v, want ErrUnsafePath", err)
			}
			assertNothingOutside(t, parent)
		})
	}
}

func TestExtractRejectsEscapingSymlinks(t *testing.T) {
	skipIfNoUnixSemantics(t)
	targets := map[string]string{
		"absolute":                     "/etc/passwd",
		"parent":                       "../..",
		"parent file":                  "../../outside",
		"deep parent":                  "../../../outside",
		"dotdot after plain component": "sub/../..",
		"dotdot after plain stays in":  "sub/..",
		"backslash":                    `..\outside`,
	}
	for _, b := range builders {
		for label, target := range targets {
			t.Run(b.name+"/"+label, func(t *testing.T) {
				archive := b.build(t, []entry{
					{name: "app/", dir: true},
					{name: "app/link", link: target},
				})
				parent, dest := destInSandbox(t)
				if err := Extract(archive, dest, Limits{}); !errors.Is(err, ErrUnsafeSymlink) {
					t.Fatalf("err = %v, want ErrUnsafeSymlink", err)
				}
				assertNothingOutside(t, parent)
				assertEmptyDir(t, dest)
			})
		}
	}
}

func TestExtractRefusesWritingThroughArchiveSymlink(t *testing.T) {
	skipIfNoUnixSemantics(t)
	for _, b := range builders {
		t.Run(b.name, func(t *testing.T) {
			// "d" is an in-tree symlink to the root; writing "d/file" must not
			// be allowed to follow it (the same trick with a link that climbs
			// out is what makes "sub/.." targets dangerous).
			archive := b.build(t, []entry{
				{name: "d", link: "."},
				{name: "d/file", body: "x"},
			})
			parent, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{}); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("err = %v, want ErrUnsafePath", err)
			}
			assertNothingOutside(t, parent)
		})
	}
}

func TestExtractRefusesOverwritingEarlierSymlink(t *testing.T) {
	skipIfNoUnixSemantics(t)
	for _, b := range builders {
		t.Run(b.name, func(t *testing.T) {
			archive := b.build(t, []entry{
				{name: "real.txt", body: "r"},
				{name: "alias", link: "real.txt"},
				{name: "alias", body: "overwrite through the link"},
			})
			_, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{}); !errors.Is(err, ErrDuplicateEntry) {
				t.Fatalf("err = %v, want ErrDuplicateEntry", err)
			}
		})
	}
}

func TestExtractDuplicateFile(t *testing.T) {
	for _, b := range builders {
		t.Run(b.name, func(t *testing.T) {
			archive := b.build(t, []entry{{name: "f", body: "1"}, {name: "f", body: "2"}})
			_, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{}); !errors.Is(err, ErrDuplicateEntry) {
				t.Fatalf("err = %v, want ErrDuplicateEntry", err)
			}
		})
	}
}

// A macOS .app keeps its framework symlinks. This mirrors the usual layout.
func TestExtractKeepsRelativeSymlinksInsideTree(t *testing.T) {
	skipIfNoUnixSemantics(t)
	entries := []entry{
		{name: "TokenMetrics.app/", dir: true},
		{name: "TokenMetrics.app/Contents/MacOS/tokenmetrics", body: "bin", mode: 0o755},
		{name: "TokenMetrics.app/Contents/Frameworks/X.framework/Versions/A/lib", body: "lib"},
		{name: "TokenMetrics.app/Contents/Frameworks/X.framework/Versions/Current", link: "A"},
		{name: "TokenMetrics.app/Contents/Frameworks/X.framework/lib", link: "Versions/Current/lib"},
		{name: "TokenMetrics.app/Contents/Resources/bin-link", link: "../MacOS/tokenmetrics"},
		{name: "TokenMetrics.app/Contents/Resources/dir/up2", link: "../../MacOS/tokenmetrics"},
	}
	for _, b := range builders {
		t.Run(b.name, func(t *testing.T) {
			_, dest := destInSandbox(t)
			if err := Extract(b.build(t, entries), dest, Limits{}); err != nil {
				t.Fatal(err)
			}
			fw := filepath.Join(dest, "TokenMetrics.app", "Contents", "Frameworks", "X.framework")
			for link, want := range map[string]string{
				filepath.Join(fw, "Versions", "Current"):                                       "A",
				filepath.Join(fw, "lib"):                                                       "Versions/Current/lib",
				filepath.Join(dest, "TokenMetrics.app", "Contents", "Resources", "bin-link"):   "../MacOS/tokenmetrics",
				filepath.Join(dest, "TokenMetrics.app", "Contents", "Resources", "dir", "up2"): "../../MacOS/tokenmetrics",
			} {
				got, err := os.Readlink(link)
				if err != nil || got != want {
					t.Errorf("Readlink(%s) = %q, %v; want %q", link, got, err, want)
				}
			}
			// The kept links resolve to the real files.
			if got := readFile(t, filepath.Join(fw, "lib")); got != "lib" {
				t.Errorf("chained symlink content = %q", got)
			}
			if got := readFile(t, filepath.Join(dest, "TokenMetrics.app", "Contents", "Resources", "bin-link")); got != "bin" {
				t.Errorf("relative symlink content = %q", got)
			}
			info, err := os.Stat(filepath.Join(dest, "TokenMetrics.app", "Contents", "MacOS", "tokenmetrics"))
			if err != nil || info.Mode().Perm() != 0o755 {
				t.Errorf("binary mode = %v, %v", info.Mode(), err)
			}
		})
	}
}

func TestExtractRejectsSpecialTarEntries(t *testing.T) {
	for name, typ := range map[string]byte{
		"hard link": tar.TypeLink,
		"fifo":      tar.TypeFifo,
		"char dev":  tar.TypeChar,
	} {
		t.Run(name, func(t *testing.T) {
			archive := buildTarGz(t, []entry{{name: "x", typ: typ, link: "target"}})
			_, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{}); !errors.Is(err, ErrUnsupportedEntry) {
				t.Fatalf("err = %v, want ErrUnsupportedEntry", err)
			}
		})
	}
}

func TestExtractDropsSpecialPermissionBits(t *testing.T) {
	skipIfNoUnixSemantics(t)
	archive := buildTarGz(t, []entry{{name: "suid", body: "x", mode: 0o4755}})
	_, dest := destInSandbox(t)
	if err := Extract(archive, dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dest, "suid"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		t.Errorf("special bits survived: %v", info.Mode())
	}
}

func TestExtractLimits(t *testing.T) {
	big := strings.Repeat("a", 1000)
	for _, b := range builders {
		t.Run(b.name+"/total size", func(t *testing.T) {
			archive := b.build(t, []entry{{name: "a", body: big}, {name: "b", body: big}})
			parent, dest := destInSandbox(t)
			err := Extract(archive, dest, Limits{MaxTotalBytes: 1500})
			if !errors.Is(err, ErrArchiveLimit) {
				t.Fatalf("err = %v, want ErrArchiveLimit", err)
			}
			assertNothingOutside(t, parent)
			assertEmptyDir(t, dest)
		})
		t.Run(b.name+"/entry count", func(t *testing.T) {
			archive := b.build(t, []entry{{name: "a", body: "1"}, {name: "b", body: "2"}, {name: "c", body: "3"}})
			_, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{MaxEntries: 2}); !errors.Is(err, ErrArchiveLimit) {
				t.Fatalf("err = %v, want ErrArchiveLimit", err)
			}
			assertEmptyDir(t, dest)
		})
		t.Run(b.name+"/within limits", func(t *testing.T) {
			archive := b.build(t, []entry{{name: "a", body: big}, {name: "b", body: big}})
			_, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{MaxTotalBytes: 2000, MaxEntries: 2}); err != nil {
				t.Fatalf("exactly at the limits must pass: %v", err)
			}
		})
	}
}

// A zip whose directory claims small sizes but whose data is larger cannot
// slip past the byte budget; Go's zip reader reports the mismatch.
func TestExtractZipLyingHeaderIsNotTrusted(t *testing.T) {
	archive := buildZip(t, []entry{{name: "a", body: strings.Repeat("z", 5000)}})
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	// Patch the central directory's uncompressed size (offset 24 of the
	// central header, signature PK\x01\x02) down to 10 bytes.
	idx := bytes.Index(raw, []byte("PK\x01\x02"))
	if idx < 0 {
		t.Fatal("no central directory")
	}
	raw[idx+24], raw[idx+25], raw[idx+26], raw[idx+27] = 10, 0, 0, 0
	if err := os.WriteFile(archive, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, dest := destInSandbox(t)
	if err := Extract(archive, dest, Limits{MaxTotalBytes: 100}); err == nil {
		t.Fatal("expected the extraction to fail")
	}
	assertEmptyDir(t, dest)
}

func TestExtractReadOnlyDirectoryDoesNotBlockChildren(t *testing.T) {
	skipIfNoUnixSemantics(t)
	for _, b := range builders {
		t.Run(b.name, func(t *testing.T) {
			archive := b.build(t, []entry{
				{name: "ro/", dir: true, mode: 0o555},
				{name: "ro/file", body: "x"},
			})
			_, dest := destInSandbox(t)
			if err := Extract(archive, dest, Limits{}); err != nil {
				t.Fatal(err)
			}
			// Owner write is always kept so the tree stays removable.
			info, err := os.Stat(filepath.Join(dest, "ro"))
			if err != nil || info.Mode().Perm()&0o200 == 0 {
				t.Errorf("dir mode = %v, %v", info.Mode(), err)
			}
		})
	}
}

func TestCheckSymlinkTarget(t *testing.T) {
	tests := []struct {
		rel, target string
		ok          bool
	}{
		{"a", "b", true},
		{"a", "./b", true},
		{"a", ".", true},
		{"a/l", "..", true}, // the root itself
		{"a/l", "../b", true},
		{"a/b/l", "../../c/d", true},
		{"a/l", "../../x", false},
		{"l", "..", false},
		{"a/l", "b/../c", false},
		{"a/l", "b/..", false},
		{"a", "", false},
		{"a", "/abs", false},
		{"a", `b\c`, false},
		{"a", "b\x00c", false},
		{"a", strings.Repeat("x/", 3000), false},
	}
	for _, tt := range tests {
		err := checkSymlinkTarget(tt.rel, tt.target)
		if (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrUnsafeSymlink)) {
			t.Errorf("checkSymlinkTarget(%q, %q) = %v, want ok=%v", tt.rel, tt.target, err, tt.ok)
		}
	}
}
