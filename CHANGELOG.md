# Changelog

## [0.3.1]

- Show a provider menu when the CLI starts without flags in an interactive terminal.
- Add `--apple` and `--cloudflare` to select a provider directly.
- Support Apple measurements in the interactive dashboard with live payload, Mbps, estimated RPM, cancellation, and reruns.
- Add Apple `--h2` and `--h3` shortcuts and accept the shared lite flags.
- Display Apple throughput in Mbps in text output. JSON fields continue to use bit/s.

## [0.3.0]

### Added

- Add `-provider apple` for Apple CDN measurements with HTTP/2 or HTTP/3 over QUIC. Use `-s` for sequential phases, `-v` for details, and `-c` for JSON. Exit codes distinguish success, measurement failure, invalid arguments, and cancellation.
- Add an optional interactive TUI with speed curves, provisional P90, network metrics, measurement details, warnings, cancellation, and reruns.
- Add `-metrics-file` for Prometheus textfile snapshots after each completed, failed, or canceled run, including TUI reruns.
- Export measurement availability, native NQS points, outcome, completion time, and build version without connection-identifying labels.
- Replace snapshots through a same-directory temporary file and rename, preserving existing permission bits and rejecting symlink targets.

### Changed

- Update the Go dependencies within their existing major versions.
- Add `github.com/quic-go/quic-go` v0.66.0 for HTTP/3.
- Send the Chrome 159 User-Agent on Cloudflare and Apple HTTP requests.
- Disable ANSI progress and colors on `TERM=dumb` terminals.


## [0.2.1] - 2026-11-08

### Added

- Add Makefile commands for help, tests, race checks, coverage, vet, CI-pinned lint, formatting, and a combined `check` target.
- Add `install-local`, `verify-install`, and `version` targets for managing the installed CLI without requiring a system-wide installation.
- Document the management commands and runtime-manager overrides. Plain `make` continues to build the CLI without running tests or installing it.

Measurement behavior is unchanged from 0.2.0.

## [0.2.0] - 2026-11-08

### Added

- Show the selected Full or Lite mode for each direction, planned HTTP payload, and loaded-latency and packet-loss settings at startup.
- Include mode descriptions, traffic estimates, and command examples in `-help`.
- Show the latest completed sample's speed or latency in terminal progress, and announce each phase before its first request.
- Adapt progress to terminal width, with a compact format for narrow windows.
- Print `Test complete.` only when all required measurements succeed.
- Support local installation through `make install`, including custom prefixes.

### Changed

- Update the shared HTTP User-Agent to Chrome 157 on macOS.
- Update Pion WebRTC, ICE, TURN, terminal support, and their runtime dependencies to the latest stable versions available on the release date, within existing major versions.
- Add regression coverage for mode summaries, planned payload totals, terminal widths, disabled features, and completion status.

The phase plan, timing formulas, bandwidth P90, and NQS scoring remain unchanged. Progress counts completed, failed, and skipped planned work; it does not estimate time remaining. Lite limits individual request sizes, not total traffic.

[0.2.0]: https://github.com/fun-ed/go-speed-cloudflare-cli/compare/v0.1.0...v0.2.0
[0.2.1]: https://github.com/fun-ed/go-speed-cloudflare-cli/compare/v0.2.0...v0.2.1
[0.3.0]: https://github.com/fun-ed/go-speed-cloudflare-cli/compare/v0.2.1...v0.3.0
[0.3.1]: https://github.com/fun-ed/go-speed-cloudflare-cli/compare/v0.3.0...v0.3.1
