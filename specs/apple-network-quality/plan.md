# Apple Network Quality integration plan

English edition of design revision r2. The reviewed source hashes and the implementation decisions that followed are recorded in the [review log](review.md). The [measurement specification](methodology.md) describes the shipped algorithm. This is a bounded integration with an external measurement service. The shared CLI and release workflow need regression checks. The maintainer owns implementation approval and the release decision.

## Goal

Add Apple CDN measurements to the existing Go CLI under `-provider apple`. Keep Cloudflare as the default. Apple mode runs upload and download in parallel by default, with `-s` for sequential phases, `-v` for details, and `-c` for JSON. Support explicit HTTP/2 and HTTP/3 selection. Update compatible dependencies, README, and changelog, then verify builds and publish `v0.3.0`.

## Architecture

[Editable draw.io diagram](architecture.drawio)

```mermaid
flowchart LR
    CLI[CLI flags] -->|default| CF[Cloudflare speed test]
    CLI -->|-provider apple| A[Apple speed test]
    A -->|fetch config| CONFIG[Apple CDN configuration]
    CONFIG -->|URLs and CDN host| A
    A -->|h2 or h3| LOAD[Idle probes and transfer load]
    LOAD -->|HTTPS or QUIC| CDN[Apple CDN endpoints]
    LOAD --> OUT[Text or JSON]
```

`main.go` validates flags and dispatches by provider. The Apple runner owns configuration parsing, connection setup, measurement, and output. Cloudflare retains its existing phases, P90, WebRTC, NQS, dashboard, and Prometheus output.

| Scope | Flags | Apple behavior |
| --- | --- | --- |
| Shared | `-provider`, `-download`, `-upload` | `cloudflare` is the default. Apple runs both directions unless a direction is selected. |
| Shared | `-timeout`, `-no-color`, `-no-progress` | `-timeout` defaults to 30 seconds per request. Each load phase also has a 20-second deadline. Apple text output has no animation or color. |
| Shared | `-help`, `-version` | Runs offline. |
| Apple | `-protocol`, `-s`, `-v`, `-c` | Defaults to h2, parallel operation, and a text summary. |
| Cloudflare | `-lite`, `-lite-download`, `-lite-upload`, `-loaded-latency`, `-packet-loss`, `-turn-creds-url`, `-turn-server`, `-tui`, `-metrics-file` | Explicit use with Apple exits 2, including false and empty values. |

Cloudflare rejects explicit Apple-only flags before making requests. The JSON schema belongs to this CLI. Missing values are omitted, diagnostics go to stderr, and valid partial results remain available. Invalid arguments exit 2, measurement failures exit 1, and cancellation exits 130.

## Configuration and transport

- Read size-limited v1 JSON from the fixed Apple HTTPS configuration URL using HTTP/2. Reject redirects. Prefer the HTTPS-specific fields and accept their corresponding aliases. Validate the endpoint URLs as absolute HTTPS URLs on `mensura.cdn-apple.com` with the default port and without user information or fragments.
- If present, `test_endpoint` must be a DNS host under `aaplimg.com`. Use it as the dial destination while keeping the URL authority, TLS SNI, and certificate validation tied to the URL host. Use the URL host when the setting is absent. Avoid sending user credentials or logging raw responses or public IPs.
- Keep configurations and measurements on direct connections. Use Go `net/http` for h2 and `quic-go/http3` for h3 over UDP. Validate the negotiated protocol. Failure on h3 produces an error and never implies a successful h2 measurement. Provide internal fixture configuration for local tests.

## Planned measurement

Five small requests establish median idle latency. Run up to four independent connections per selected direction. Parallel directions share a window of at most 20 seconds. Sequential phases each have up to 20 seconds and join all their work before the next phase. The per-run payload limits are 512 MiB down and 256 MiB up, excluding probe traffic, protocol overhead, and transport read-ahead. The validation budget for this project was separately limited to 1 GB total.

Use acknowledged POST payload and bytes read from successful GET responses. Failed uploads still consume the upload budget. Use elapsed time before cleanup as the denominator. Track each probe pair with one fresh connection and one connection carrying load. The design trims the slowest 5 percent of each probe series, converts the two trimmed means independently to RPM, and averages the rates. Parallel mode provides one RPM and sequential mode provides a result for each direction. Insufficient pairs leave RPM unavailable.

The implementation adapted upload request sizes for slow connections, bounded HTTP/3 downloads with Range requests, and started idle timing after the handshake. The [measurement specification](methodology.md) records these refinements. Apple uses its own load generation, handshake measurements, and convergence rules. This CLI labels RPM as an estimate.

## Alternatives

| Option | Trade-off |
| --- | --- |
| Independent Go runner | Supports the three target operating systems and isolates the existing Cloudflare path. Adds a QUIC dependency and a measurement algorithm to maintain. |
| Wrap macOS `networkQuality` | Gives native measurements and JSON. Depends on Apple's utility and its OS-specific flags. |
| Import or port sing-box | The referenced package lives on the `testing` branch and was absent from the latest published module on pkg.go.dev. Its source license is GPL-3.0-or-later. Use it as background only. |
| Keep Cloudflare only | Avoids a new dependency and leaves Apple and QUIC support unavailable in this CLI. |

## Implementation and verification

1. Add CLI dispatch and local tests for h2, h3, TLS verification, redirect rejection, malformed configuration, and offline help and version.
2. Implement bounded parallel and serial measurements, probe pairing, cancellation and joined cleanup, and output. Verify overlap, byte accounting, single-direction operation, partial results, and stable JSON with local fixtures and race checks.
3. Add `quic-go` v0.66.0. Update other dependencies within their current major versions in a separate commit. Keep Go 1.26, run `go mod tidy`, and update the README, changelog, and measurement specification.
4. Run `make GO='mise exec go@1.26 -- go' GOFMT='mise exec go@1.26 -- gofmt' check`. Verify `CGO_ENABLED=0` builds for Darwin amd64/arm64, Linux amd64/arm64, and Windows amd64. Test h2 parallel and h3 serial on macOS and Linux within the approved budget. A full live pass requires both throughputs, idle latency, and the expected RPM fields. Record Windows runtime coverage and any remaining gaps before requesting release approval.
5. After independent implementation review and maintainer approval, push to `fun-ed/master` and publish `v0.3.0` through the existing tag workflow. Confirm the five release archives and the checksum file. Cloudflare users can keep their existing commands. Users can return to the preceding release if required.

## Evidence

- The Apple config returned v1 with `test_endpoint`, HTTPS fields, and aliases. The 1-byte small object returned HTTP 200 over h2 and h3 using both standard DNS and the assigned CDN host with the original authority. [Apple CDN configuration](https://mensura.cdn-apple.com/api/v1/gm/config)
- The local `networkQuality` manual documents serial, JSON, verbose, h2, and h3 options. The server contract specifies small and large downloads and discarded POST payload. [Network Quality Server specification](https://github.com/network-quality/server/blob/main/SERVER_SPEC.md)
- The responsiveness draft distinguishes foreign and self probes. The public validation and independent review results are in the [review log](review.md). [IETF responsiveness draft](https://datatracker.ietf.org/doc/draft-ietf-ippm-responsiveness/)
