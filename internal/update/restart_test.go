package update

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type recordedStart struct {
	calls [][]string
	err   error
}

func (r *recordedStart) start(name string, args ...string) error {
	r.calls = append(r.calls, append([]string{name}, args...))
	return r.err
}

func TestRestartWith(t *testing.T) {
	target := filepath.Join(t.TempDir(), "app")
	writeFile(t, target, "x", 0o755)

	rec := &recordedStart{}
	if err := restartWith(target, rec.start); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("start called %d times, want 1", len(rec.calls))
	}
	got := strings.Join(rec.calls[0], " ")
	want := target
	if runtime.GOOS == "darwin" {
		want = "open -n " + target
	}
	if got != want {
		t.Errorf("command = %q, want %q", got, want)
	}
}

func TestRestartWithStartFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app")
	writeFile(t, target, "x", 0o755)

	boom := errors.New("cannot exec")
	err := restartWith(target, (&recordedStart{err: boom}).start)
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want it to wrap the start failure", err)
	}
}

func TestRestartWithMissingTarget(t *testing.T) {
	rec := &recordedStart{}
	if err := restartWith(filepath.Join(t.TempDir(), "gone"), rec.start); err == nil {
		t.Fatal("want an error")
	}
	if len(rec.calls) != 0 {
		t.Errorf("nothing must be started, got %v", rec.calls)
	}
}

func TestRestartWithRelativeTarget(t *testing.T) {
	// The file exists relative to the working directory, so a bare Stat would
	// pass; exec would then search PATH instead.
	t.Chdir(t.TempDir())
	writeFile(t, "tokenmetrics", "x", 0o755)
	for _, target := range []string{"tokenmetrics", "./tokenmetrics", "-n"} {
		rec := &recordedStart{}
		if err := restartWith(target, rec.start); err == nil {
			t.Errorf("%q: want an error", target)
		}
		if len(rec.calls) != 0 {
			t.Errorf("%q: nothing must be started, got %v", target, rec.calls)
		}
	}
}
