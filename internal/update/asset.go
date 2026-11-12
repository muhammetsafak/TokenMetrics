package update

import (
	"errors"
	"fmt"
)

// ChecksumsAssetName is the release asset holding the sha256sum listing.
const ChecksumsAssetName = "SHA256SUMS.txt"

// ErrNoAsset means the release has no archive for the platform (or the
// platform is not supported at all).
var ErrNoAsset = errors.New("update: no release asset for this platform")

// ErrNoChecksums means the release has no SHA256SUMS.txt asset.
var ErrNoChecksums = errors.New("update: release has no " + ChecksumsAssetName)

// AssetName returns the archive name published by the release workflow for
// tag on the given GOOS/GOARCH, or ErrNoAsset for an unsupported platform.
func AssetName(tag, goos, goarch string) (string, error) {
	var suffix string
	switch {
	case goos == "windows" && goarch == "amd64":
		suffix = "windows-amd64.zip"
	case goos == "darwin" && (goarch == "amd64" || goarch == "arm64"):
		suffix = "macos-universal.zip"
	case goos == "linux" && goarch == "amd64":
		suffix = "linux-amd64.tar.gz"
	default:
		return "", fmt.Errorf("%w: %s/%s", ErrNoAsset, goos, goarch)
	}
	return fmt.Sprintf("tokenmetrics-%s-%s", tag, suffix), nil
}

// FindAsset returns the platform archive of r.
func (r Release) FindAsset(goos, goarch string) (Asset, error) {
	name, err := AssetName(r.Tag, goos, goarch)
	if err != nil {
		return Asset{}, err
	}
	for _, a := range r.Assets {
		if a.Name == name {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("%w: %s is not attached to %s", ErrNoAsset, name, r.Tag)
}

// FindChecksums returns the SHA256SUMS.txt asset of r.
func (r Release) FindChecksums() (Asset, error) {
	for _, a := range r.Assets {
		if a.Name == ChecksumsAssetName {
			return a, nil
		}
	}
	return Asset{}, ErrNoChecksums
}
