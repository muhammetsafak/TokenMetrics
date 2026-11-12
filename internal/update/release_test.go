package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
)

const releasesJSON = `[
 {"tag_name":"v1.2.0","draft":false,"prerelease":false,"html_url":"https://github.com/o/r/releases/tag/v1.2.0",
  "assets":[{"name":"a.zip","browser_download_url":"https://github.com/o/r/a.zip","size":42}]},
 {"tag_name":"not-a-version","draft":false,"prerelease":false,"html_url":"x","assets":[]},
 {"tag_name":"v1.3.0-rc.1","draft":false,"prerelease":true,"html_url":"y","assets":[]},
 {"tag_name":"v1.1.0","draft":true,"prerelease":false,"html_url":"z","assets":[]}
]`

func TestReleasesDecodesAndFiltersTags(t *testing.T) {
	var gotPath, gotQuery, gotAccept, gotUA string
	srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		gotAccept, gotUA = r.Header.Get("Accept"), r.Header.Get("User-Agent")
		w.Write([]byte(releasesJSON))
	}))
	c := newTestClient(t, srv, Config{CurrentVersion: "v1.0.0"})

	rels, err := c.Releases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/repos/muhammetsafak/TokenMetrics/releases" || gotQuery != "per_page=20" {
		t.Errorf("request = %s?%s", gotPath, gotQuery)
	}
	if gotAccept != "application/vnd.github+json" || gotUA != "TokenMetrics/v1.0.0" {
		t.Errorf("headers Accept=%q UA=%q", gotAccept, gotUA)
	}
	if len(rels) != 3 {
		t.Fatalf("got %d releases, want 3 (invalid tag dropped): %+v", len(rels), rels)
	}
	first := rels[0]
	if first.Tag != "v1.2.0" || first.URL == "" || len(first.Assets) != 1 ||
		first.Assets[0].Name != "a.zip" || first.Assets[0].Size != 42 ||
		first.Assets[0].URL != "https://github.com/o/r/a.zip" {
		t.Errorf("first release decoded wrongly: %+v", first)
	}
	if !rels[1].Prerelease || !rels[2].Draft {
		t.Errorf("flags not decoded: %+v", rels)
	}
}

func TestReleasesStatusError(t *testing.T) {
	srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	_, err := newTestClient(t, srv, Config{}).Releases(context.Background())
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusForbidden {
		t.Fatalf("err = %v, want StatusError 403", err)
	}
}

func TestReleasesBadJSON(t *testing.T) {
	srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{not json`))
	}))
	if _, err := newTestClient(t, srv, Config{}).Releases(context.Background()); err == nil {
		t.Fatal("expected a decode error")
	}
}

func rel(tag string, draft, pre bool) Release {
	v, err := ParseVersion(tag)
	if err != nil {
		panic(err)
	}
	return Release{Tag: tag, Version: v, Draft: draft, Prerelease: pre}
}

func TestLatest(t *testing.T) {
	all := []Release{
		rel("v1.0.0", false, false),
		rel("v1.1.0", false, false),
		rel("v1.2.0", true, false), // draft
		rel("v1.3.0-rc.1", false, true),
		rel("v1.3.0-rc.10", false, true),
		rel("v1.3.0-rc.2", false, true),
		rel("v0.9.0", false, false),
	}
	tests := []struct {
		name    string
		current string
		beta    bool
		skipped string
		want    string // "" = up to date
	}{
		{"stable channel ignores prerelease and draft", "v1.0.0", false, "", "v1.1.0"},
		{"beta channel takes highest prerelease", "v1.0.0", true, "", "v1.3.0-rc.10"},
		{"draft is never offered", "v1.1.0", false, "", ""},
		{"already latest stable", "v1.1.0", false, "", ""},
		{"downgrade refused", "v2.0.0", true, "", ""},
		{"equal version refused", "v1.3.0-rc.10", true, "", ""},
		{"skipped exact version", "v1.0.0", false, "v1.1.0", ""},
		{"skipped only drops that version", "v1.0.0", true, "v1.3.0-rc.10", "v1.3.0-rc.2"},
		{"skipped older version has no effect", "v1.0.0", false, "v1.0.5", "v1.1.0"},
		{"invalid skipped has no effect", "v1.0.0", false, "garbage", "v1.1.0"},
		{"prerelease current gets stable", "v1.1.0-rc.1", false, "", "v1.1.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found, err := Latest(all, tt.current, tt.beta, tt.skipped)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if found {
					t.Fatalf("found %s, want up to date", got.Tag)
				}
				return
			}
			if !found || got.Tag != tt.want {
				t.Fatalf("got %q (found=%v), want %q", got.Tag, found, tt.want)
			}
		})
	}
}

func TestLatestPrereleaseTagWithoutFlag(t *testing.T) {
	r := rel("v2.0.0-rc.1", false, false) // GitHub flag missing, tag says prerelease
	if _, found, _ := Latest([]Release{r}, "v1.0.0", false, ""); found {
		t.Fatal("a pre-release tag must not be offered on the stable channel")
	}
}

func TestLatestDevBuild(t *testing.T) {
	_, found, err := Latest([]Release{rel("v1.0.0", false, false)}, "dev", true, "")
	if !errors.Is(err, ErrDevBuild) || found {
		t.Fatalf("err=%v found=%v, want ErrDevBuild", err, found)
	}
}

func TestCheck(t *testing.T) {
	var hits atomic.Int32
	srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(releasesJSON))
	}))
	c := newTestClient(t, srv, Config{})

	if _, _, err := c.Check(context.Background(), "dev", false, ""); !errors.Is(err, ErrDevBuild) {
		t.Fatalf("dev: err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("a dev build must not hit the network")
	}
	r, found, err := c.Check(context.Background(), "v1.0.0", false, "")
	if err != nil || !found || r.Tag != "v1.2.0" {
		t.Fatalf("Check = %+v found=%v err=%v", r, found, err)
	}
	if _, found, _ := c.Check(context.Background(), "v1.2.0", false, ""); found {
		t.Fatal("expected up to date")
	}
}

func TestCheckURL(t *testing.T) {
	c := New(Config{})
	tests := []struct {
		raw  string
		want error
	}{
		{"https://github.com/o/r/a.zip", nil},
		{"https://api.github.com/repos", nil},
		{"https://GitHub.com:443/x", nil},
		{"https://objects.githubusercontent.com/x", nil},
		{"https://release-assets.githubusercontent.com/x", nil},
		{"http://github.com/x", ErrInsecureURL},
		{"ftp://github.com/x", ErrInsecureURL},
		{"//github.com/x", ErrInsecureURL},
		{"https://evil.com/x", ErrHostNotAllowed},
		{"https://github.com.evil.com/x", ErrHostNotAllowed},
		{"https://evilgithub.com/x", ErrHostNotAllowed},
		{"https://github.com:8443/x", ErrHostNotAllowed},
		{"https://user:pw@github.com/x", ErrHostNotAllowed},
		{"https:///x", ErrHostNotAllowed},
	}
	for _, tt := range tests {
		u, err := url.Parse(tt.raw)
		if err != nil {
			t.Fatalf("parse %q: %v", tt.raw, err)
		}
		if got := c.checkURL(u); !errors.Is(got, tt.want) {
			t.Errorf("checkURL(%q) = %v, want %v", tt.raw, got, tt.want)
		}
	}
}

func TestRequestRejectsInsecureAndForeignHosts(t *testing.T) {
	plain := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	}))

	// Host not on the allowlist.
	c := New(Config{APIBase: plain.URL, AllowedHosts: []string{"github.com"}, HTTPClient: plain.Client()})
	if _, err := c.Releases(context.Background()); !errors.Is(err, ErrHostNotAllowed) {
		t.Errorf("foreign host: err = %v, want ErrHostNotAllowed", err)
	}

	// http:// base URL.
	insecure := newTestClient(t, plain, Config{})
	insecure.cfg.APIBase = "http://" + hostOf(t, plain)
	if _, err := insecure.Releases(context.Background()); !errors.Is(err, ErrInsecureURL) {
		t.Errorf("http base: err = %v, want ErrInsecureURL", err)
	}
}

func TestRedirectGuard(t *testing.T) {
	other := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	}))
	hostForHTTP := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})) // only its host:port is used, under an http:// scheme

	tests := []struct {
		name     string
		location func(self string) string
		want     error
	}{
		{"to a disallowed host", func(string) string { return other.URL + "/x" }, ErrHostNotAllowed},
		{"to http", func(string) string { return "http://" + hostOf(t, hostForHTTP) + "/x" }, ErrInsecureURL},
		{"endless loop", func(self string) string { return self + "/loop" }, ErrTooManyRedirects},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var self string
			srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, tt.location(self), http.StatusFound)
			}))
			self = srv.URL
			_, err := newTestClient(t, srv, Config{}).Releases(context.Background())
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestRedirectToAllowedHostIsFollowed(t *testing.T) {
	target := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(releasesJSON))
	}))
	srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	c := newTestClient(t, srv, Config{}, hostOf(t, target))
	if rels, err := c.Releases(context.Background()); err != nil || len(rels) != 3 {
		t.Fatalf("rels=%d err=%v", len(rels), err)
	}
}

func TestRedirectLimitIsExactlyFive(t *testing.T) {
	for _, tt := range []struct {
		redirects int
		want      error
	}{
		{0, nil},
		{1, nil},
		{5, nil},
		{6, ErrTooManyRedirects},
		{7, ErrTooManyRedirects},
	} {
		t.Run(fmt.Sprintf("%d redirects", tt.redirects), func(t *testing.T) {
			var served atomic.Int32
			var self string
			srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if int(served.Add(1)) <= tt.redirects {
					http.Redirect(w, r, self+"/next", http.StatusFound)
					return
				}
				w.Write([]byte(`[]`))
			}))
			self = srv.URL
			_, err := newTestClient(t, srv, Config{}).Releases(context.Background())
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestUserAgentWithoutCurrentVersion(t *testing.T) {
	var ua string
	srv := newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Write([]byte(`[]`))
	}))
	c := newTestClient(t, srv, Config{})
	c.cfg.CurrentVersion = ""
	if _, err := c.Releases(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ua != "TokenMetrics/dev" {
		t.Errorf("User-Agent = %q, want TokenMetrics/dev", ua)
	}
}

func TestLatestSkippedIsExactTagOnly(t *testing.T) {
	// rc.01 and rc.1 have equal precedence but are different tags.
	releases := []Release{rel("v1.2.0-rc.01", false, true)}
	got, found, err := Latest(releases, "v1.0.0", true, "v1.2.0-rc.1")
	if err != nil || !found || got.Tag != "v1.2.0-rc.01" {
		t.Fatalf("got %q found=%v err=%v; skipping rc.1 must not skip rc.01", got.Tag, found, err)
	}
	if _, found, _ := Latest(releases, "v1.0.0", true, "v1.2.0-rc.01"); found {
		t.Fatal("the exact skipped tag must be ignored")
	}
}
