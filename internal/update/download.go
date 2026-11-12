package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// Download-related sentinel errors.
var (
	// ErrChecksum means the downloaded archive does not match its entry in
	// SHA256SUMS.txt. The file is deleted before this is returned.
	ErrChecksum = errors.New("update: checksum mismatch")
	// ErrChecksumMissing means SHA256SUMS.txt has no entry for the archive.
	ErrChecksumMissing = errors.New("update: archive is not listed in " + ChecksumsAssetName)
	// ErrChecksumFormat means SHA256SUMS.txt is malformed or contradicts
	// itself.
	ErrChecksumFormat = errors.New("update: malformed " + ChecksumsAssetName)
	// ErrSizeMismatch means the archive size differs from what the release
	// metadata or Content-Length announced.
	ErrSizeMismatch = errors.New("update: archive size does not match the announced size")
)

// Downloaded describes a verified archive on disk.
type Downloaded struct {
	// Path is the temporary archive file; the caller removes it.
	Path string
	// Asset is the release asset it came from.
	Asset Asset
	// SHA256 is the verified lowercase hex digest.
	SHA256 string
}

// Download fetches SHA256SUMS.txt, then streams the platform archive of rel
// into a new temporary file inside dir (os.TempDir when empty), hashing it on
// the fly. The file is removed again on any error, including ErrChecksum.
func (c *Client) Download(ctx context.Context, rel Release, goos, goarch, dir string) (*Downloaded, error) {
	asset, err := rel.FindAsset(goos, goarch)
	if err != nil {
		return nil, err
	}
	sums, err := rel.FindChecksums()
	if err != nil {
		return nil, err
	}
	if asset.Size > c.cfg.MaxArchiveBytes {
		return nil, fmt.Errorf("%w: announced %d bytes", ErrTooLarge, asset.Size)
	}

	want, err := c.fetchChecksum(ctx, sums, asset.Name)
	if err != nil {
		return nil, err
	}

	resp, err := c.get(ctx, asset.URL, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.ContentLength > c.cfg.MaxArchiveBytes {
		return nil, fmt.Errorf("%w: announced %d bytes", ErrTooLarge, resp.ContentLength)
	}
	if resp.ContentLength >= 0 && asset.Size > 0 && resp.ContentLength != asset.Size {
		return nil, fmt.Errorf("%w: Content-Length %d, release says %d", ErrSizeMismatch, resp.ContentLength, asset.Size)
	}

	f, err := os.CreateTemp(dir, "tokenmetrics-update-*"+archiveExt(asset.Name))
	if err != nil {
		return nil, fmt.Errorf("update: create temp file: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, c.cfg.MaxArchiveBytes+1))
	if err != nil {
		return nil, fmt.Errorf("update: download %s: %w", asset.Name, err)
	}
	if n > c.cfg.MaxArchiveBytes {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrTooLarge, c.cfg.MaxArchiveBytes)
	}
	if asset.Size > 0 && n != asset.Size {
		return nil, fmt.Errorf("%w: got %d bytes, release says %d", ErrSizeMismatch, n, asset.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return nil, fmt.Errorf("%w: %s", ErrChecksum, asset.Name)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("update: write %s: %w", f.Name(), err)
	}
	ok = true
	return &Downloaded{Path: f.Name(), Asset: asset, SHA256: want}, nil
}

// fetchChecksum downloads SHA256SUMS.txt and returns the digest of name.
func (c *Client) fetchChecksum(ctx context.Context, sums Asset, name string) (string, error) {
	resp, err := c.get(ctx, sums.URL, "text/plain, application/octet-stream")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := readLimited(resp.Body, c.cfg.MaxChecksumBytes)
	if err != nil {
		return "", err
	}
	return lookupChecksum(data, name)
}

// lookupChecksum finds name in sha256sum output: "<64 hex>  <name>" or
// "<64 hex> *<name>". Several entries for the same name must agree.
func lookupChecksum(data []byte, name string) (string, error) {
	var found string
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(line) < 64+2 || line[64] != ' ' {
			return "", fmt.Errorf("%w: unexpected line", ErrChecksumFormat)
		}
		sum := strings.ToLower(line[:64])
		if _, err := hex.DecodeString(sum); err != nil {
			return "", fmt.Errorf("%w: bad digest", ErrChecksumFormat)
		}
		file := line[65:]
		file = strings.TrimPrefix(file, " ") // text mode separator
		file = strings.TrimPrefix(file, "*") // binary mode marker
		if file != name {
			continue
		}
		if found != "" && found != sum {
			return "", fmt.Errorf("%w: conflicting entries for %s", ErrChecksumFormat, name)
		}
		found = sum
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("%w: %v", ErrChecksumFormat, err)
	}
	if found == "" {
		return "", fmt.Errorf("%w: %s", ErrChecksumMissing, name)
	}
	return found, nil
}

// archiveExt returns ".zip" or ".tar.gz" for an archive name, "" otherwise.
func archiveExt(name string) string {
	lower := strings.ToLower(path.Base(name))
	switch {
	case strings.HasSuffix(lower, ".tar.gz"):
		return ".tar.gz"
	case strings.HasSuffix(lower, ".zip"):
		return ".zip"
	}
	return ""
}
