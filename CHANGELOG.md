# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Prices for Claude Fable 5.2, Claude Opus 5.6 and Claude Sonnet 5.6.

### Changed

- Gemini 4 Argon is priced at its list price ($4 input, $20 output, $0.20 cache
  read per 1M tokens); the promotional price ended on 2026-11-30.

### Fixed

- Usage of models without a known price no longer shows a cost of $0.00: it
  shows "hesaplanamadı", and totals that include it are marked as a lower
  bound (≥). Cost limits follow the same rule.

## [0.2.0-rc.1] - 2026-12-19

### Added

- In-app updates: the app finds new releases on GitHub, verifies the archive
  against `SHA256SUMS.txt`, installs it in place and applies it on the next
  restart. Settings has a new **Güncelleme** tab with the modes **Kapalı**,
  **Sor** (default) and **Otomatik**, an opt-in beta channel and a **Şimdi
  kontrol et** button that also works while updates are off.

### Changed

- Updated dependencies, including Wails 2.17.2, modernc.org/sqlite 1.64.0 and
  Echo 4.16.3.

## [0.1.0] - 2026-11-08

### Added

- Usage collection from Claude Code, Codex CLI and Gemini CLI logs, and from the
  Anthropic and OpenAI Admin APIs.
- Overview with totals, a token chart, a subscription limits card and a model
  comparison table; comparison, project, limits, data and settings screens.
- Estimated costs from an editable price table, and estimated 5-hour and weekly
  subscription limit tracking.
- Budget alerts as OS notifications and as an alert state of the tray icon.
- System tray icon; on macOS a template icon that follows the menu bar
  appearance.
- Manual entry, CSV import, and JSON and CSV export.
- Admin API keys stored in the OS keychain.

[Unreleased]: https://github.com/muhammetsafak/TokenMetrics/compare/v0.2.0-rc.1...HEAD
[0.2.0-rc.1]: https://github.com/muhammetsafak/TokenMetrics/releases/tag/v0.2.0-rc.1
[0.1.0]: https://github.com/muhammetsafak/TokenMetrics/releases/tag/v0.1.0
