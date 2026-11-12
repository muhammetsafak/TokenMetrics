package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Extraction defaults.
const (
	DefaultMaxExtractedBytes   = 500 << 20
	DefaultMaxExtractedEntries = 10000

	// maxSymlinkTargetBytes bounds a symlink target read from an archive.
	maxSymlinkTargetBytes = 4096
)

// Extraction-related sentinel errors.
var (
	// ErrUnsupportedArchive means the file is neither .zip nor .tar.gz.
	ErrUnsupportedArchive = errors.New("update: unsupported archive type")
	// ErrDestNotEmpty means the extraction target exists and is not an empty
	// directory.
	ErrDestNotEmpty = errors.New("update: extraction target is not an empty directory")
	// ErrUnsafePath means an entry would land outside the target (absolute
	// path, "..", or a path through a symlink created by the archive).
	ErrUnsafePath = errors.New("update: archive entry escapes the target directory")
	// ErrUnsafeSymlink means a symlink points outside the target directory or
	// uses a target shape that cannot be proven to stay inside.
	ErrUnsafeSymlink = errors.New("update: archive symlink escapes the target directory")
	// ErrUnsupportedEntry means an entry type other than file, directory or
	// symlink (hard link, device, FIFO, ...).
	ErrUnsupportedEntry = errors.New("update: unsupported archive entry type")
	// ErrArchiveLimit means the archive exceeds the entry-count or extracted
	// size limit.
	ErrArchiveLimit = errors.New("update: archive exceeds extraction limits")
	// ErrDuplicateEntry means two entries resolve to the same path.
	ErrDuplicateEntry = errors.New("update: duplicate archive entry")
)

// Limits bounds an extraction. Zero fields select the defaults.
type Limits struct {
	MaxTotalBytes int64
	MaxEntries    int
}

func (l Limits) withDefaults() Limits {
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = DefaultMaxExtractedBytes
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultMaxExtractedEntries
	}
	return l
}

// Extract unpacks a .zip or .tar.gz archive into dest, which must be missing
// (it is created) or an empty directory. Entries that escape dest, hard links
// and special files are rejected, symlinks are kept only when they provably
// stay inside dest, and file permission bits (without setuid/setgid/sticky)
// are preserved. On any error everything extracted so far is removed again.
func Extract(archivePath, dest string, lim Limits) (err error) {
	lim = lim.withDefaults()
	var extract func(string, *extractor) error
	switch archiveExt(archivePath) {
	case ".zip":
		extract = extractZip
	case ".tar.gz":
		extract = extractTarGz
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedArchive, filepath.Base(archivePath))
	}

	if err := prepareDest(dest); err != nil {
		return err
	}
	x := &extractor{dest: dest, remaining: lim.MaxTotalBytes, maxEntries: lim.MaxEntries}
	defer func() {
		if err != nil {
			removeContents(dest)
		}
	}()
	if err := extract(archivePath, x); err != nil {
		return err
	}
	return x.finishDirs()
}

func prepareDest(dest string) error {
	info, err := os.Lstat(dest)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return os.MkdirAll(dest, 0o755)
	case err != nil:
		return err
	case !info.IsDir():
		return ErrDestNotEmpty
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return ErrDestNotEmpty
	}
	return nil
}

// removeContents deletes everything inside dir but keeps dir itself. Extracted
// directories keep owner-writable permissions until finishDirs, so a plain
// RemoveAll succeeds.
func removeContents(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}

// extractor holds the state shared by the zip and tar front ends.
type extractor struct {
	dest       string
	remaining  int64
	maxEntries int
	entries    int
	// dirModes are applied after all content is written, deepest first, so a
	// read-only directory cannot block its own children.
	dirModes map[string]fs.FileMode
}

func (x *extractor) countEntry() error {
	x.entries++
	if x.entries > x.maxEntries {
		return fmt.Errorf("%w: more than %d entries", ErrArchiveLimit, x.maxEntries)
	}
	return nil
}

// cleanEntryName validates an archive entry name and returns its slash-separated
// relative path, or "" for the archive root ("." / "./").
func cleanEntryName(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	rel := path.Clean(name)
	if rel == "." {
		return "", nil
	}
	if !filepath.IsLocal(filepath.FromSlash(rel)) || path.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	return rel, nil
}

// target maps a validated relative path to a filesystem path.
func (x *extractor) target(rel string) string {
	return filepath.Join(x.dest, filepath.FromSlash(rel))
}

// ensureParents creates the parent directories of rel below dest, refusing to
// pass through anything that is not a real directory (in particular a symlink
// the archive created earlier).
func (x *extractor) ensureParents(rel string) error {
	dir := path.Dir(rel)
	if dir == "." {
		return nil
	}
	cur := x.dest
	for _, part := range strings.Split(dir, "/") {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
		case err != nil:
			return err
		case !info.IsDir():
			return fmt.Errorf("%w: %q passes through a non-directory", ErrUnsafePath, rel)
		}
	}
	return nil
}

func (x *extractor) addDir(rel string, mode fs.FileMode) error {
	if err := x.countEntry(); err != nil {
		return err
	}
	if rel == "" {
		return nil
	}
	if err := x.ensureParents(rel); err != nil {
		return err
	}
	p := x.target(rel)
	info, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(p, 0o755); err != nil {
			return err
		}
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%w: %q", ErrDuplicateEntry, rel)
	}
	if x.dirModes == nil {
		x.dirModes = map[string]fs.FileMode{}
	}
	x.dirModes[p] = mode.Perm() | 0o700
	return nil
}

func (x *extractor) addFile(rel string, mode fs.FileMode, declared int64, src io.Reader) error {
	if err := x.countEntry(); err != nil {
		return err
	}
	if rel == "" {
		return fmt.Errorf("%w: file entry without a name", ErrUnsafePath)
	}
	if declared > x.remaining {
		return fmt.Errorf("%w: extracted size exceeds the limit", ErrArchiveLimit)
	}
	if err := x.ensureParents(rel); err != nil {
		return err
	}
	perm := mode.Perm() | 0o600
	// O_EXCL also refuses to write through an existing symlink.
	f, err := os.OpenFile(x.target(rel), os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %q", ErrDuplicateEntry, rel)
		}
		return err
	}
	// The declared size can lie; the real byte count is what is budgeted.
	n, copyErr := io.Copy(f, io.LimitReader(src, x.remaining+1))
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("update: extract %q: %w", rel, copyErr)
	}
	if n > x.remaining {
		return fmt.Errorf("%w: extracted size exceeds the limit", ErrArchiveLimit)
	}
	x.remaining -= n
	if closeErr != nil {
		return closeErr
	}
	// Re-apply the mode: the umask may have stripped execute bits.
	return os.Chmod(x.target(rel), perm)
}

func (x *extractor) addSymlink(rel, linkTarget string) error {
	if err := x.countEntry(); err != nil {
		return err
	}
	if rel == "" {
		return fmt.Errorf("%w: symlink entry without a name", ErrUnsafePath)
	}
	if err := checkSymlinkTarget(rel, linkTarget); err != nil {
		return err
	}
	if err := x.ensureParents(rel); err != nil {
		return err
	}
	if _, err := os.Lstat(x.target(rel)); err == nil {
		return fmt.Errorf("%w: %q", ErrDuplicateEntry, rel)
	}
	if err := os.Symlink(filepath.FromSlash(linkTarget), x.target(rel)); err != nil {
		return fmt.Errorf("update: create symlink %q: %w", rel, err)
	}
	return nil
}

// checkSymlinkTarget accepts only relative targets of the shape
// "../" * k followed by plain components, whose lexical resolution stays
// inside the extraction root. A ".." after a plain component is refused
// because the lexical result could differ from the real one once another
// symlink of the archive sits in that component ("a -> ." then "b -> a/.."
// would climb out of the root). With only leading ".." the walk starts from a
// real directory (extraction never writes through symlinks) and can only go
// down afterwards, so any chain of accepted symlinks stays inside.
func checkSymlinkTarget(rel, target string) error {
	bad := func() error { return fmt.Errorf("%w: %q -> %q", ErrUnsafeSymlink, rel, target) }
	if target == "" || len(target) > maxSymlinkTargetBytes ||
		strings.ContainsAny(target, "\x00\\") || strings.HasPrefix(target, "/") {
		return bad()
	}
	// Depth of the directory that holds the link, relative to the root.
	depth := strings.Count(rel, "/")
	seenPlain := false
	for _, part := range strings.Split(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if seenPlain {
				return bad()
			}
			depth--
			if depth < 0 {
				return bad()
			}
		default:
			seenPlain = true
		}
	}
	return nil
}

// finishDirs applies the recorded directory permissions, deepest first.
func (x *extractor) finishDirs() error {
	paths := make([]string, 0, len(x.dirModes))
	for p := range x.dirModes {
		paths = append(paths, p)
	}
	sort.Slice(paths, func(i, j int) bool { return len(paths[i]) > len(paths[j]) })
	for _, p := range paths {
		if err := os.Chmod(p, x.dirModes[p]); err != nil {
			return err
		}
	}
	return nil
}

func extractZip(archivePath string, x *extractor) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		if errors.Is(err, zip.ErrInsecurePath) {
			return fmt.Errorf("%w: %v", ErrUnsafePath, err)
		}
		return fmt.Errorf("update: open zip: %w", err)
	}
	defer zr.Close()

	if len(zr.File) > x.maxEntries {
		return fmt.Errorf("%w: %d entries", ErrArchiveLimit, len(zr.File))
	}
	var declared uint64
	for _, f := range zr.File {
		declared += f.UncompressedSize64
		if declared > uint64(x.remaining) {
			return fmt.Errorf("%w: declared size exceeds the limit", ErrArchiveLimit)
		}
	}

	for _, f := range zr.File {
		// Windows tools sometimes write backslash separators into zips.
		rel, err := cleanEntryName(strings.ReplaceAll(f.Name, `\`, "/"))
		if err != nil {
			return err
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			err = x.addDir(rel, mode)
		case mode.IsRegular():
			err = func() error {
				rc, err := f.Open()
				if err != nil {
					return err
				}
				defer rc.Close()
				return x.addFile(rel, mode, int64(f.UncompressedSize64), rc)
			}()
		case mode&fs.ModeSymlink != 0:
			err = func() error {
				rc, err := f.Open()
				if err != nil {
					return err
				}
				defer rc.Close()
				data, err := io.ReadAll(io.LimitReader(rc, maxSymlinkTargetBytes+1))
				if err != nil {
					return err
				}
				return x.addSymlink(rel, string(data))
			}()
		default:
			err = fmt.Errorf("%w: %q (%s)", ErrUnsupportedEntry, f.Name, mode.Type())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func extractTarGz(archivePath string, x *extractor) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("update: open gzip: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			if errors.Is(err, tar.ErrInsecurePath) {
				return fmt.Errorf("%w: %v", ErrUnsafePath, err)
			}
			return fmt.Errorf("update: read tar: %w", err)
		}
		if strings.Contains(hdr.Name, `\`) {
			return fmt.Errorf("%w: %q", ErrUnsafePath, hdr.Name)
		}
		rel, err := cleanEntryName(hdr.Name)
		if err != nil {
			return err
		}
		mode := fs.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeXGlobalHeader:
			continue // PAX metadata, not a file
		case tar.TypeDir:
			err = x.addDir(rel, mode)
		case tar.TypeReg:
			err = x.addFile(rel, mode, hdr.Size, tr)
		case tar.TypeSymlink:
			err = x.addSymlink(rel, hdr.Linkname)
		default:
			err = fmt.Errorf("%w: %q (type %q)", ErrUnsupportedEntry, hdr.Name, string(hdr.Typeflag))
		}
		if err != nil {
			return err
		}
	}
}
