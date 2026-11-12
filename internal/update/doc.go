// Package update is the platform-independent core of the in-app updater
// (ADR-009). It finds a newer release on GitHub, picks the platform archive,
// downloads it while verifying it against the release's SHA256SUMS.txt and
// unpacks it safely into a scratch directory.
//
// Replacing the running application and the UI integration are out of scope
// here. The package only returns sentinel errors; turning them into user
// facing text is the caller's job.
//
// Network access is restricted: only https URLs are accepted, every request
// and every redirect hop must target an allowlisted GitHub host, and at most
// five redirects are followed. The HTTP client is plain net/http rather than
// internal/httpx on purpose: httpx buffers whole bodies in memory (the archive
// must be streamed to disk and hashed on the fly) and it retries transport
// errors, which would turn a rejected redirect into a long retry loop.
package update
