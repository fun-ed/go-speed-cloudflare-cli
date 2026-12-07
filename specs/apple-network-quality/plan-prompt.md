# Apple Network Quality planning and implementation prompts

## Plan the architecture

Design an Apple Network Quality integration for `fun-ed/go-speed-cloudflare-cli`. Keep Cloudflare as the default. Apple mode must support parallel and sequential download and upload, verbose output, JSON, HTTP/2, and HTTP/3 over QUIC.

1. Read the repository instructions, CLI entry point, existing measurement specification, and release workflow. Verify Apple's current configuration, the `networkQuality` manual, the server contract, the IETF responsiveness draft, and the relevant sing-box code and license. Use small requests for transport checks and report load-test evidence separately.
2. Compare a native Go runner, a wrapper around Apple's CLI, reuse of existing implementations, and keeping Cloudflare only. Specify the flag matrix, TLS authority, CDN routing validation, protocol failures, traffic limits, RPM assumptions, compatibility, rollback, and release ownership. Draw both providers, the configuration source, the measurement endpoints, and the result flow.
3. Save `plan.md`, an editable `architecture.drawio`, and `review.md` under `specs/apple-network-quality/`. Set review depth under architecture governance. Freeze a revision and record its SHA256. Use a different model family for independent review and record each disposition. Preserve prior candidates and validate the revision, hash, and round on re-review.
4. Define acceptance for local h2 and h3, overlap and serial cleanup, cancellation, JSON, missing measurements, byte accounting, five CGO-disabled release builds, and bounded Apple CDN validation. Execute implementation, live tests, and release only within the approved scope.

## Implement the approved design

Read the [plan](plan.md), [review log](review.md), [architecture](architecture.drawio), [methodology](methodology.md), and repository `AGENTS.md`. This project approved the r2 design with a total live validation budget of 1 GB.

- Implement `-provider apple`, parallel and serial operation, `-v`, `-c`, and direction selection. Reject incompatible provider flags before connecting. Keep default Cloudflare behavior and offline help and version.
- Read Apple v1 configuration over HTTP/2. Validate hostnames, HTTPS URLs, certificate authority, and redirects. Route to the configured CDN when present and preserve the original URL authority and TLS identity.
- Use h2 by default and `quic-go/http3` for explicit h3. Follow the methodology for connection and payload bounds, probe timing, missing results, and status codes. Send the project User-Agent on Apple and Cloudflare requests.
- Update dependencies within their current major versions and commit those updates separately from the feature's QUIC requirement. Keep Go 1.26 and CGO-disabled release builds. Update README, changelog, and measurement docs.
- Run local fixture tests and `make GO='mise exec go@1.26 -- go' GOFMT='mise exec go@1.26 -- gofmt' check`. Verify the five targets in `.goreleaser.yml`. Keep public validation under the approved budget and record its platform, protocol, mode, statuses, and bytes. Omit IPs and credentials.
- Submit the frozen code to independent review. Preserve existing local `.serena/` state. After the maintainer approves the validation evidence and publishes as `fun-ed`, verify the `master` and `v0.3.0` refs, the five release archives, and the checksum file.

Report commands, actual test results, known gaps, commit SHAs, and the release link after publication.
