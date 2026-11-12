package update

import (
	"errors"
	"testing"
)

func TestAssetName(t *testing.T) {
	tests := []struct {
		goos, goarch, want string
	}{
		{"windows", "amd64", "tokenmetrics-v1.2.3-windows-amd64.zip"},
		{"darwin", "arm64", "tokenmetrics-v1.2.3-macos-universal.zip"},
		{"darwin", "amd64", "tokenmetrics-v1.2.3-macos-universal.zip"},
		{"linux", "amd64", "tokenmetrics-v1.2.3-linux-amd64.tar.gz"},
	}
	for _, tt := range tests {
		got, err := AssetName("v1.2.3", tt.goos, tt.goarch)
		if err != nil || got != tt.want {
			t.Errorf("AssetName(%s/%s) = %q, %v; want %q", tt.goos, tt.goarch, got, err, tt.want)
		}
	}
	for _, p := range [][2]string{{"linux", "arm64"}, {"windows", "arm64"}, {"windows", "386"}, {"freebsd", "amd64"}} {
		if _, err := AssetName("v1.2.3", p[0], p[1]); !errors.Is(err, ErrNoAsset) {
			t.Errorf("AssetName(%v) err = %v, want ErrNoAsset", p, err)
		}
	}
}

func TestFindAsset(t *testing.T) {
	r := Release{Tag: "v1.2.3", Assets: []Asset{
		{Name: "tokenmetrics-v1.2.3-windows-amd64.zip", URL: "u1"},
		{Name: "tokenmetrics-v1.2.3-macos-universal.zip", URL: "u2"},
		{Name: "tokenmetrics-v1.2.3-linux-amd64.tar.gz", URL: "u3"},
		{Name: "tokenmetrics-v9.9.9-linux-amd64.tar.gz", URL: "wrong-tag"},
		{Name: "SHA256SUMS.txt", URL: "u4"},
	}}
	for _, tt := range []struct{ goos, goarch, url string }{
		{"windows", "amd64", "u1"},
		{"darwin", "arm64", "u2"},
		{"darwin", "amd64", "u2"},
		{"linux", "amd64", "u3"},
	} {
		a, err := r.FindAsset(tt.goos, tt.goarch)
		if err != nil || a.URL != tt.url {
			t.Errorf("FindAsset(%s/%s) = %+v, %v; want url %s", tt.goos, tt.goarch, a, err, tt.url)
		}
	}
	if a, err := r.FindChecksums(); err != nil || a.URL != "u4" {
		t.Errorf("FindChecksums = %+v, %v", a, err)
	}

	// Missing asset for the platform.
	partial := Release{Tag: "v1.2.3", Assets: []Asset{{Name: "tokenmetrics-v1.2.3-windows-amd64.zip"}}}
	if _, err := partial.FindAsset("linux", "amd64"); !errors.Is(err, ErrNoAsset) {
		t.Errorf("missing asset err = %v, want ErrNoAsset", err)
	}
	// An archive of another tag must not match.
	wrongTag := Release{Tag: "v1.2.3", Assets: []Asset{{Name: "tokenmetrics-v1.2.4-linux-amd64.tar.gz"}}}
	if _, err := wrongTag.FindAsset("linux", "amd64"); !errors.Is(err, ErrNoAsset) {
		t.Errorf("wrong tag err = %v, want ErrNoAsset", err)
	}
	if _, err := partial.FindChecksums(); !errors.Is(err, ErrNoChecksums) {
		t.Errorf("missing checksums err = %v, want ErrNoChecksums", err)
	}
}
