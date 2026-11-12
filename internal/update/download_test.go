package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// downloadFixture serves one platform archive plus SHA256SUMS.txt.
type downloadFixture struct {
	t        *testing.T
	archive  []byte
	sums     string // served as SHA256SUMS.txt; defaults to a correct entry
	name     string
	release  Release
	dir      string
	client   *Client
	srv      *httptest.Server
	archHook func(w http.ResponseWriter, r *http.Request) // optional override for the archive route
}

func newDownloadFixture(t *testing.T, archive []byte, cfg Config) *downloadFixture {
	t.Helper()
	f := &downloadFixture{t: t, archive: archive, dir: t.TempDir()}
	name, err := AssetName("v1.2.0", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	f.name = name
	f.sums = fmt.Sprintf("%s  %s\n%s  other-file.txt\n", sha(archive), name, strings.Repeat("0", 64))

	mux := http.NewServeMux()
	mux.HandleFunc("/archive", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "TokenMetrics/v1.0.0" {
			t.Errorf("archive UA = %q", r.Header.Get("User-Agent"))
		}
		if f.archHook != nil {
			f.archHook(w, r)
			return
		}
		w.Write(f.archive)
	})
	mux.HandleFunc("/sums", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(f.sums))
	})
	srv := newTLSServer(t, mux)
	f.srv = srv
	f.client = newTestClient(t, srv, cfg)
	f.release = Release{Tag: "v1.2.0", Assets: []Asset{
		{Name: name, URL: srv.URL + "/archive", Size: int64(len(archive))},
		{Name: ChecksumsAssetName, URL: srv.URL + "/sums"},
	}}
	return f
}

func (f *downloadFixture) download(ctx context.Context) (*Downloaded, error) {
	return f.client.Download(ctx, f.release, "linux", "amd64", f.dir)
}

func (f *downloadFixture) assertDirEmpty() {
	f.t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(entries) != 0 {
		f.t.Fatalf("temp dir not empty: %v", entries)
	}
}

func TestDownloadSuccess(t *testing.T) {
	payload := []byte(strings.Repeat("archive-bytes", 1000))
	f := newDownloadFixture(t, payload, Config{})
	d, err := f.download(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Error("downloaded content differs")
	}
	if d.SHA256 != sha(payload) || d.Asset.Name != f.name {
		t.Errorf("result = %+v", d)
	}
	if !strings.HasSuffix(d.Path, ".tar.gz") {
		t.Errorf("temp file %q lost its archive extension", d.Path)
	}
}

func TestDownloadChecksumMismatchDeletesFile(t *testing.T) {
	f := newDownloadFixture(t, []byte("real archive"), Config{})
	f.sums = fmt.Sprintf("%s  %s\n", sha([]byte("something else")), f.name)
	if _, err := f.download(context.Background()); !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want ErrChecksum", err)
	}
	f.assertDirEmpty()
}

func TestDownloadChecksumMissingEntry(t *testing.T) {
	f := newDownloadFixture(t, []byte("x"), Config{})
	f.sums = strings.Repeat("a", 64) + "  unrelated.zip\n"
	if _, err := f.download(context.Background()); !errors.Is(err, ErrChecksumMissing) {
		t.Fatalf("err = %v, want ErrChecksumMissing", err)
	}
	f.assertDirEmpty()
}

func TestDownloadChecksumsTooLarge(t *testing.T) {
	f := newDownloadFixture(t, []byte("x"), Config{MaxChecksumBytes: 100})
	f.sums = strings.Repeat("# padding\n", 50)
	if _, err := f.download(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestDownloadMissingAssets(t *testing.T) {
	f := newDownloadFixture(t, []byte("x"), Config{})
	noSums := f.release
	noSums.Assets = noSums.Assets[:1]
	if _, err := f.client.Download(context.Background(), noSums, "linux", "amd64", f.dir); !errors.Is(err, ErrNoChecksums) {
		t.Errorf("no sums: err = %v, want ErrNoChecksums", err)
	}
	if _, err := f.client.Download(context.Background(), f.release, "windows", "amd64", f.dir); !errors.Is(err, ErrNoAsset) {
		t.Errorf("no asset: err = %v, want ErrNoAsset", err)
	}
}

func TestDownloadSizeLimit(t *testing.T) {
	t.Run("announced size over the limit", func(t *testing.T) {
		f := newDownloadFixture(t, []byte(strings.Repeat("a", 100)), Config{MaxArchiveBytes: 50})
		if _, err := f.download(context.Background()); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err = %v, want ErrTooLarge", err)
		}
		f.assertDirEmpty()
	})
	t.Run("content length over the limit", func(t *testing.T) {
		f := newDownloadFixture(t, []byte(strings.Repeat("a", 100)), Config{MaxArchiveBytes: 50})
		f.release.Assets[0].Size = 0 // metadata says nothing; Content-Length does
		if _, err := f.download(context.Background()); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err = %v, want ErrTooLarge", err)
		}
		f.assertDirEmpty()
	})
	t.Run("streamed body over the limit", func(t *testing.T) {
		payload := []byte(strings.Repeat("a", 100))
		f := newDownloadFixture(t, payload, Config{MaxArchiveBytes: 50})
		f.release.Assets[0].Size = 0
		f.archHook = func(w http.ResponseWriter, r *http.Request) {
			// Flushing before the end makes the response chunked: no
			// Content-Length is announced.
			w.Write(payload[:10])
			w.(http.Flusher).Flush()
			w.Write(payload[10:])
		}
		if _, err := f.download(context.Background()); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err = %v, want ErrTooLarge", err)
		}
		f.assertDirEmpty()
	})
}

func TestDownloadSizeMismatch(t *testing.T) {
	f := newDownloadFixture(t, []byte("0123456789"), Config{})
	f.release.Assets[0].Size = 4 // release metadata disagrees with the real archive
	if _, err := f.download(context.Background()); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("err = %v, want ErrSizeMismatch", err)
	}
	f.assertDirEmpty()
}

func TestDownloadStatusError(t *testing.T) {
	f := newDownloadFixture(t, []byte("x"), Config{})
	f.archHook = func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
	var se *StatusError
	if _, err := f.download(context.Background()); !errors.As(err, &se) || se.StatusCode != 404 {
		t.Fatalf("err = %v, want StatusError 404", err)
	}
	f.assertDirEmpty()
}

func TestDownloadRejectsBadURLs(t *testing.T) {
	f := newDownloadFixture(t, []byte("x"), Config{})
	f.release.Assets[0].URL = "http://" + hostOf(t, f.srv) + "/archive"
	if _, err := f.download(context.Background()); !errors.Is(err, ErrInsecureURL) {
		t.Errorf("http archive: err = %v, want ErrInsecureURL", err)
	}
	f.release.Assets[0].URL = "https://evil.example/archive"
	if _, err := f.download(context.Background()); !errors.Is(err, ErrHostNotAllowed) {
		t.Errorf("foreign archive host: err = %v, want ErrHostNotAllowed", err)
	}
	f.assertDirEmpty()
}

func TestDownloadRejectsRedirectToForeignHost(t *testing.T) {
	foreign := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the redirect target must never be contacted")
		w.Write([]byte("x"))
	}))
	f := newDownloadFixture(t, []byte("x"), Config{})
	f.archHook = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, foreign.URL+"/archive", http.StatusFound)
	}
	if _, err := f.download(context.Background()); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("err = %v, want ErrHostNotAllowed", err)
	}
	f.assertDirEmpty()
}

func TestDownloadHonorsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newDownloadFixture(t, []byte("0123456789"), Config{})
	f.release.Assets[0].Size = 0
	f.archHook = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("0123"))
		w.(http.Flusher).Flush()
		cancel() // the client gives up mid-download
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	if _, err := f.download(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	f.assertDirEmpty()
}

func TestLookupChecksum(t *testing.T) {
	h1, h2 := strings.Repeat("a", 64), strings.Repeat("B", 64)
	tests := []struct {
		name    string
		data    string
		file    string
		want    string
		wantErr error
	}{
		{"text mode", h1 + "  app.zip\n", "app.zip", h1, nil},
		{"binary mode marker", h1 + " *app.zip\n", "app.zip", h1, nil},
		{"uppercase digest is normalized", h2 + "  app.zip\n", "app.zip", strings.ToLower(h2), nil},
		{"CRLF line endings", h1 + "  app.zip\r\n" + h2 + "  b.zip\r\n", "b.zip", strings.ToLower(h2), nil},
		{"blank lines tolerated", "\n" + h1 + "  app.zip\n\n", "app.zip", h1, nil},
		{"agreeing duplicates", h1 + "  app.zip\n" + h1 + " *app.zip\n", "app.zip", h1, nil},
		{"conflicting duplicates", h1 + "  app.zip\n" + h2 + "  app.zip\n", "app.zip", "", ErrChecksumFormat},
		{"missing", h1 + "  other.zip\n", "app.zip", "", ErrChecksumMissing},
		{"suffix of a name does not match", h1 + "  xapp.zip\n", "app.zip", "", ErrChecksumMissing},
		{"short digest", "abc  app.zip\n", "app.zip", "", ErrChecksumFormat},
		{"non-hex digest", strings.Repeat("z", 64) + "  app.zip\n", "app.zip", "", ErrChecksumFormat},
		{"no separator", h1 + "app.zip\n", "app.zip", "", ErrChecksumFormat},
		{"empty file", "", "app.zip", "", ErrChecksumMissing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := lookupChecksum([]byte(tt.data), tt.file)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Fatalf("got %q, %v; want %q, %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
