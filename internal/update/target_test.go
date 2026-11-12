package update

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInstallStatus(t *testing.T) {
	tests := []struct {
		s    InstallStatus
		name string
		err  error
	}{
		{InstallOK, "ok", nil},
		{InstallNotWritable, "not_writable", ErrNotWritable},
		{InstallManaged, "managed", ErrManagedInstall},
	}
	for _, tt := range tests {
		if tt.s.String() != tt.name {
			t.Errorf("%d.String() = %q, want %q", int(tt.s), tt.s.String(), tt.name)
		}
		if err := tt.s.Err(); !errors.Is(err, tt.err) || (tt.err == nil) != (err == nil) {
			t.Errorf("%s.Err() = %v, want %v", tt.name, err, tt.err)
		}
	}
	if InstallStatus(99).Err() == nil {
		t.Error("unknown status must be an error")
	}
}

func TestIsManaged(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	tests := []struct {
		name   string
		goos   string
		target string
		env    map[string]string
		want   bool
	}{
		{"appimage", "linux", "/tmp/.mount_x/tokenmetrics", map[string]string{"APPIMAGE": "/home/u/T.AppImage"}, true},
		{"usr bin", "linux", "/usr/bin/tokenmetrics", nil, true},
		{"usr local", "linux", "/usr/local/bin/tokenmetrics", nil, true},
		{"opt", "linux", "/opt/tokenmetrics/tokenmetrics", nil, true},
		{"snap", "linux", "/snap/tokenmetrics/1/tokenmetrics", nil, true},
		{"unclean usr path", "linux", "/home/u/../../usr/bin/x", nil, true},
		{"home", "linux", "/home/u/bin/tokenmetrics", nil, false},
		{"lookalike prefix", "linux", "/usrlocal/tokenmetrics", nil, false},
		{"empty appimage", "linux", "/home/u/tokenmetrics", map[string]string{"APPIMAGE": ""}, false},
		{"darwin ignores usr", "darwin", "/usr/local/T.app", nil, false},
		{"darwin ignores appimage", "darwin", "/Applications/T.app", map[string]string{"APPIMAGE": "x"}, false},
		{"windows", "windows", `C:\Program Files\T\t.exe`, nil, false},
	}
	for _, tt := range tests {
		if got := isManaged(tt.target, tt.goos, env(tt.env)); got != tt.want {
			t.Errorf("%s: isManaged = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestCanInstall(t *testing.T) {
	noEnv := func(string) string { return "" }

	t.Run("writable", func(t *testing.T) {
		dir := t.TempDir()
		if got := canInstall(filepath.Join(dir, "app"), runtime.GOOS, noEnv); got != InstallOK {
			t.Errorf("status = %v, want ok", got)
		}
		if got := names(t, dir); len(got) != 0 {
			t.Errorf("the probe left files behind: %v", got)
		}
	})
	t.Run("not writable", func(t *testing.T) {
		dir := t.TempDir()
		if !makeReadOnly(t, dir) {
			return
		}
		if got := canInstall(filepath.Join(dir, "app"), runtime.GOOS, noEnv); got != InstallNotWritable {
			t.Errorf("status = %v, want not_writable", got)
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "gone", "app")
		if got := canInstall(missing, runtime.GOOS, noEnv); got != InstallNotWritable {
			t.Errorf("status = %v, want not_writable", got)
		}
	})
	t.Run("appimage wins over writable", func(t *testing.T) {
		env := func(k string) string {
			if k == "APPIMAGE" {
				return "/x.AppImage"
			}
			return ""
		}
		if got := canInstall(filepath.Join(t.TempDir(), "app"), "linux", env); got != InstallManaged {
			t.Errorf("status = %v, want managed", got)
		}
	})
	t.Run("usr path", func(t *testing.T) {
		if got := canInstall("/usr/bin/tokenmetrics", "linux", noEnv); got != InstallManaged {
			t.Errorf("status = %v, want managed", got)
		}
	})
	t.Run("exported wrapper", func(t *testing.T) {
		t.Setenv("APPIMAGE", "")
		if got := CanInstall(filepath.Join(t.TempDir(), "app")); got != InstallOK {
			t.Errorf("status = %v, want ok", got)
		}
	})
}

func TestResolveTarget(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS == "darwin" {
		exe := filepath.Join(root, "Apps", "TokenMetrics.app", "Contents", "MacOS", "tokenmetrics")
		writeFile(t, exe, "x", 0o755)
		want := filepath.Join(root, "Apps", "TokenMetrics.app")

		got, err := resolveTarget(exe)
		if err != nil || got != want {
			t.Errorf("bundle: got %q, %v; want %q", got, err, want)
		}

		// A launcher symlink resolves to the bundle behind it.
		link := filepath.Join(root, "launcher")
		if err := os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
		if got, err := resolveTarget(link); err != nil || got != want {
			t.Errorf("symlink: got %q, %v; want %q", got, err, want)
		}

		// Outside a bundle there is nothing to replace.
		bare := filepath.Join(root, "bin", "tokenmetrics")
		writeFile(t, bare, "x", 0o755)
		if _, err := resolveTarget(bare); !errors.Is(err, ErrNotInstallable) {
			t.Errorf("bare binary: err = %v, want ErrNotInstallable", err)
		}

		// Right shape but not an .app directory.
		odd := filepath.Join(root, "Odd", "Contents", "MacOS", "tokenmetrics")
		writeFile(t, odd, "x", 0o755)
		if _, err := resolveTarget(odd); !errors.Is(err, ErrNotInstallable) {
			t.Errorf("non-.app: err = %v, want ErrNotInstallable", err)
		}
		hidden := filepath.Join(root, ".app", "Contents", "MacOS", "tokenmetrics")
		writeFile(t, hidden, "x", 0o755)
		if _, err := resolveTarget(hidden); !errors.Is(err, ErrNotInstallable) {
			t.Errorf("bare .app: err = %v, want ErrNotInstallable", err)
		}
		return
	}

	exe := filepath.Join(root, "bin", "tokenmetrics")
	writeFile(t, exe, "x", 0o755)
	if got, err := resolveTarget(exe); err != nil || got != exe {
		t.Errorf("got %q, %v; want %q", got, err, exe)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(root, "launcher")
		if err := os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
		if got, err := resolveTarget(link); err != nil || got != exe {
			t.Errorf("symlink: got %q, %v; want %q", got, err, exe)
		}
	}
	if _, err := resolveTarget(filepath.Join(root, "missing")); err == nil {
		t.Error("missing executable must be an error")
	}
}

func TestResolveTargetOfRunningTest(t *testing.T) {
	got, err := ResolveTarget()
	if runtime.GOOS == "darwin" {
		// `go test` binaries live in a temp dir, outside any bundle.
		if !errors.Is(err, ErrNotInstallable) {
			t.Errorf("err = %v, want ErrNotInstallable (got %q)", err, got)
		}
		return
	}
	if err != nil || got == "" {
		t.Errorf("got %q, %v", got, err)
	}
}
