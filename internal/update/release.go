package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Defaults for Config.
const (
	// DefaultAPIBase is the GitHub REST API root.
	DefaultAPIBase = "https://api.github.com"
	// Repository is the GitHub "owner/name" releases are read from.
	Repository = "muhammetsafak/TokenMetrics"

	releasesPerPage = 20
	// maxReleaseListBytes bounds the release list JSON. Twenty releases with
	// long notes stay well below this.
	maxReleaseListBytes = 8 << 20
	maxRedirects        = 5
)

// DefaultAllowedHosts are the hosts a request or redirect may target.
var DefaultAllowedHosts = []string{
	"github.com",
	"api.github.com",
	"objects.githubusercontent.com",
	"release-assets.githubusercontent.com",
}

// Network-related sentinel errors.
var (
	// ErrInsecureURL means a URL (or redirect target) is not https.
	ErrInsecureURL = errors.New("update: only https URLs are allowed")
	// ErrHostNotAllowed means a URL (or redirect target) is outside the host
	// allowlist.
	ErrHostNotAllowed = errors.New("update: host is not allowed")
	// ErrTooManyRedirects means more than five redirects were followed.
	ErrTooManyRedirects = errors.New("update: too many redirects")
	// ErrTooLarge means a response is bigger than its size limit.
	ErrTooLarge = errors.New("update: response too large")
)

// StatusError is a non-200 answer from the server.
type StatusError struct {
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("update: unexpected HTTP status %d", e.StatusCode)
}

// Config configures a Client. Zero values select the defaults.
type Config struct {
	// APIBase is the GitHub API root; tests point it at an httptest server.
	APIBase string
	// AllowedHosts replaces DefaultAllowedHosts. An entry without a port
	// matches that hostname on the default https port only; an entry with a
	// port ("127.0.0.1:4443") matches exactly that host:port.
	AllowedHosts []string
	// HTTPClient supplies the transport (and TLS roots, for tests). It is
	// copied; its CheckRedirect is always replaced by the allowlist guard.
	HTTPClient *http.Client
	// CurrentVersion is only used for the User-Agent header.
	CurrentVersion string
	// MaxArchiveBytes caps the downloaded archive (default 200 MiB).
	MaxArchiveBytes int64
	// MaxChecksumBytes caps SHA256SUMS.txt (default 64 KiB).
	MaxChecksumBytes int64
}

// Client talks to GitHub Releases. It is safe for concurrent use.
type Client struct {
	cfg  Config
	http *http.Client
}

// New returns a Client with defaults filled in.
func New(cfg Config) *Client {
	if cfg.APIBase == "" {
		cfg.APIBase = DefaultAPIBase
	}
	cfg.APIBase = strings.TrimRight(cfg.APIBase, "/")
	if cfg.AllowedHosts == nil {
		cfg.AllowedHosts = DefaultAllowedHosts
	}
	if cfg.MaxArchiveBytes <= 0 {
		cfg.MaxArchiveBytes = 200 << 20
	}
	if cfg.MaxChecksumBytes <= 0 {
		cfg.MaxChecksumBytes = 64 << 10
	}
	c := &Client{cfg: cfg}

	var hc http.Client
	if cfg.HTTPClient != nil {
		hc = *cfg.HTTPClient
	} else {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ResponseHeaderTimeout = 30 * time.Second
		hc.Transport = tr
	}
	hc.CheckRedirect = c.checkRedirect
	c.http = &hc
	return c
}

// checkURL enforces the https-only rule and the host allowlist.
func (c *Client) checkURL(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("%w: %s", ErrInsecureURL, u.Redacted())
	}
	if u.User != nil || u.Hostname() == "" {
		return fmt.Errorf("%w: %s", ErrHostNotAllowed, u.Redacted())
	}
	host := strings.ToLower(u.Host)
	name := strings.ToLower(u.Hostname())
	defaultPort := u.Port() == "" || u.Port() == "443"
	for _, allowed := range c.cfg.AllowedHosts {
		allowed = strings.ToLower(allowed)
		if allowed == host || (allowed == name && defaultPort) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrHostNotAllowed, u.Hostname())
}

func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return ErrTooManyRedirects
	}
	return c.checkURL(req.URL)
}

// get performs a validated GET and returns the response. The caller closes
// the body. A non-200 status is returned as *StatusError.
func (c *Client) get(ctx context.Context, rawURL, accept string) (*http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("update: bad URL: %w", err)
	}
	if err := c.checkURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("update: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	version := c.cfg.CurrentVersion
	if version == "" {
		version = "dev"
	}
	req.Header.Set("User-Agent", "TokenMetrics/"+version)
	// Ask for the bytes as stored: a transparently decompressed body would
	// hide the real Content-Length and size.
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &StatusError{StatusCode: resp.StatusCode}
	}
	return resp, nil
}

// readLimited reads at most limit bytes and fails with ErrTooLarge beyond it.
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Asset is a downloadable file attached to a release.
type Asset struct {
	Name string
	URL  string
	Size int64
}

// Release is a GitHub release with a valid version tag.
type Release struct {
	Tag        string
	Version    Version
	Draft      bool
	Prerelease bool
	// URL is the human-readable release page.
	URL    string
	Assets []Asset
}

// IsPrerelease is true when GitHub flags the release or its tag carries a
// pre-release suffix.
func (r Release) IsPrerelease() bool { return r.Prerelease || r.Version.IsPrerelease() }

type releaseJSON struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	HTMLURL    string `json:"html_url"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// Releases fetches the latest releases. Entries whose tag is not a valid
// version are dropped.
func (c *Client) Releases(ctx context.Context) ([]Release, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", c.cfg.APIBase, Repository, releasesPerPage)
	resp, err := c.get(ctx, endpoint, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body, maxReleaseListBytes)
	if err != nil {
		return nil, err
	}
	var raw []releaseJSON
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("update: decode releases: %w", err)
	}
	out := make([]Release, 0, len(raw))
	for _, r := range raw {
		v, err := ParseVersion(r.TagName)
		if err != nil {
			continue
		}
		rel := Release{
			Tag:        r.TagName,
			Version:    v,
			Draft:      r.Draft,
			Prerelease: r.Prerelease,
			URL:        r.HTMLURL,
		}
		for _, a := range r.Assets {
			rel.Assets = append(rel.Assets, Asset{Name: a.Name, URL: a.URL, Size: a.Size})
		}
		out = append(out, rel)
	}
	return out, nil
}

// Latest picks the newest release that is strictly greater than current.
// Drafts are skipped, pre-releases only count when beta is true, and a release
// whose tag is exactly skipped is ignored (no version-equivalence matching, so
// "v1.2.3-rc.1" does not also skip "v1.2.3-rc.01"). found is false when nothing qualifies (the
// application is up to date). A "dev" build yields ErrDevBuild.
func Latest(releases []Release, current string, beta bool, skipped string) (rel Release, found bool, err error) {
	cur, err := ParseCurrent(current)
	if err != nil {
		return Release{}, false, err
	}
	for _, r := range releases {
		if r.Draft || (!beta && r.IsPrerelease()) {
			continue
		}
		if r.Version.Compare(cur) <= 0 {
			continue
		}
		if skipped != "" && r.Tag == skipped {
			continue
		}
		if !found || r.Version.Compare(rel.Version) > 0 {
			rel, found = r, true
		}
	}
	return rel, found, nil
}

// Check fetches the release list and applies Latest. A "dev" build fails
// before any request is made.
func (c *Client) Check(ctx context.Context, current string, beta bool, skipped string) (Release, bool, error) {
	if _, err := ParseCurrent(current); err != nil {
		return Release{}, false, err
	}
	releases, err := c.Releases(ctx)
	if err != nil {
		return Release{}, false, err
	}
	return Latest(releases, current, beta, skipped)
}
