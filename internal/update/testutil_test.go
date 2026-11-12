package update

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// newTLSServer starts an httptest TLS server that is removed with the test.
func newTLSServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func hostOf(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

// newTestClient builds a Client that trusts srv and allows only srv's host
// (plus any extra allowed hosts).
func newTestClient(t *testing.T, srv *httptest.Server, cfg Config, extraHosts ...string) *Client {
	t.Helper()
	cfg.APIBase = srv.URL
	cfg.AllowedHosts = append([]string{hostOf(t, srv)}, extraHosts...)
	cfg.HTTPClient = srv.Client()
	if cfg.CurrentVersion == "" {
		cfg.CurrentVersion = "v1.0.0"
	}
	return New(cfg)
}
