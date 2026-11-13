# Design Notes

This page explains the design decisions that the source code refers to.

## Record identity and incremental reads

Every usage record is stored under a key made of its source and the identifier
the tool writes for it: the message ID for Claude Code (or, when it is
missing, the `requestId` or `uuid` of the log line), the `response_id` of a
`token_usage_record` for Codex CLI, and the session ID plus message ID for
Gemini CLI. Inserting a record whose key already exists changes nothing.

For each log file the application also stores how far it has read. The next
scan continues from that position instead of reading the file again.

Two consequences follow:

- Scanning is idempotent. A second scan of unchanged logs adds nothing, and the
  verification tools under `cmd/` rely on this.
- Records stay in the database after their log file is deleted. Totals computed
  from the remaining log files can therefore be lower than the stored totals;
  the verification tools report this case as inconclusive instead of as a
  mismatch.

## Secret storage

Admin API keys are stored in the operating system's credential store: Windows
Credential Manager, the macOS Keychain, or a Secret Service provider on Linux.
No key is written to disk in plain text. On Linux without a Secret Service
provider, saving a key fails with an explicit error instead of falling back to a
file.

## Release binaries

Release archives are built by GitHub Actions on native Windows, macOS and Linux
runners. The binaries are not code signed and the macOS app is not notarized,
so each operating system asks for confirmation on the first start. The
[README](../README.md) describes how to open the app on each platform.

The archive names (`tokenmetrics-<VERSION>-windows-amd64.zip`,
`tokenmetrics-<VERSION>-macos-universal.zip`,
`tokenmetrics-<VERSION>-linux-amd64.tar.gz`) and the `SHA256SUMS.txt` file are a
contract with the in-app updater (see [Updates](#updates)). The updater derives
the archive name from the release tag and looks the archive up in
`SHA256SUMS.txt`. Renaming an archive or changing the checksum file format
breaks updates for every installed version.

## Updates

The app can replace itself with a newer release (ADR-009). The steps below run
in this order, and a failure at any step leaves the installed application
as it was.

**Source and version selection.** The app lists the latest 20 releases of the
project through the GitHub Releases API. Drafts are ignored. A release is
offered only when its version is strictly greater than the running one, so the
updater never downgrades. Pre-releases count only when the beta channel is
switched on in Settings. A release the user skipped is ignored by the scheduled
check, and listed again by a manual check. A development build has no
comparable version and never checks.

**Checks.** In the **Sor** (ask) and **Otomatik** (automatic) modes a check runs
30 seconds after startup and then every 24 hours; a check that ran within the
last 24 hours is not repeated at startup, and a failed one is retried after an
hour. In the **Kapalı** (off) mode the app starts no check on its own. A check
the user asks for with **Şimdi kontrol et** runs in every mode.

**Network restrictions.** Only `https` URLs are accepted. Every request and
every redirect hop must target `github.com`, `api.github.com`,
`objects.githubusercontent.com` or `release-assets.githubusercontent.com`, and
at most five redirects are followed. The requests are unauthenticated and carry
no usage data; the `User-Agent` header holds the app version. The archive is
capped at 200 MiB, `SHA256SUMS.txt` at 64 KiB and the unpacked release at
500 MiB and 10,000 entries.

**Verification and its limit.** The updater downloads `SHA256SUMS.txt` from the
release, streams the platform archive to a temporary file while hashing it, and
deletes the file when the SHA-256 digest differs from the listed one. The
checksum file is not signed. It catches a transfer error or a corrupted mirror,
but whoever can edit a release (for example through a compromised GitHub account
or token) can replace the archive and the checksum together. A signed manifest
was left out on purpose, because the binaries are not code signed either. Treat
the update channel as exactly as trustworthy as the GitHub release.

**Installation per platform.** The archive is unpacked into a scratch directory
first, then installed next to the running application so the final step is a
rename on the same volume.

| Platform | What is replaced | How |
|---|---|---|
| Windows | `tokenmetrics.exe` | The running file is renamed to `tokenmetrics.exe.old` and the new one takes its name, because Windows cannot overwrite a running executable. The next start removes the `.old` file. |
| macOS | `TokenMetrics.app` | The new bundle is copied next to the old one and checked with `codesign --verify --deep --strict` (the release bundles carry an ad-hoc signature). The quarantine attribute is cleared, then the old bundle is renamed to `.old` and the new one is put in place. |
| Linux | `tokenmetrics` | The new file is renamed over the old one. The running process keeps the old file open, so this is safe. |

If the last step fails, the previous installation is put back. The new version
runs after the app restarts; until then the old one keeps running.

**Installations that are not updated.** The updater does not install when the
app is managed by something else or cannot write to its own directory: on Linux
an AppImage or a path under `/usr/`, `/opt/` or `/snap/`; on any platform a
directory the current user cannot write to; on macOS a binary outside an `.app`
bundle. The app then shows the new version with a link to the release page, and
the user installs it by hand. On a platform that has no release archive the
check cannot tell beforehand: the install fails with an error and nothing is
replaced.
