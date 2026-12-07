# Apple Network Quality measurement

Apple mode fetches the [Apple CDN configuration](https://mensura.cdn-apple.com/api/v1/gm/config) over HTTP/2. It uses the version 1 small-download, large-download, and upload URLs, preferring the HTTPS-specific keys over their aliases. The configured CDN host can route the measurement connection while the URL host remains the HTTPS authority and TLS server identity. The client validates the endpoints, requires TLS 1.3 and a trusted certificate, and rejects redirects. Measurements use the selected protocol for both load and probes. HTTP/3 uses QUIC over UDP and reports failure if the requested transport is unavailable.

If the CDN hostname resolves to multiple addresses, HTTP/3 tries them in order with a two-second idle handshake timeout per address. The request deadline still bounds all attempts.

## Throughput and latency

The median of successful small GETs before load is the idle latency. Its timer starts after the connection is established. Up to four independent load connections in each selected direction run streaming GETs or bounded POSTs. Each upload connection starts with a 256 KiB POST and doubles its payload after a completed request that took less than 250 ms, up to 4 MiB. Parallel mode starts both directions in the same phase. Serial mode completes and joins each phase before starting the next.

Throughput is measured in payload bits per second over the elapsed phase. Download payload counts bytes read from successful HTTP responses. Upload payload contributes after the server acknowledges a completed POST with a successful status. The phase ends at its time or payload limit. The traffic budget also counts issued uploads that fail. TLS, QUIC, TCP, retransmissions, probe traffic, and read-ahead buffers can add network traffic beyond the counted payload.

HTTP/2 streams the large object. HTTP/3 requests 2 MiB ranges so a large response can finish while a small probe waits on the same QUIC connection.

The ranged requests repeat request and response setup. Throughput and RPM comparisons should use the same protocol and mode.

In verbose output, `completed_transfers` counts downloads read to the end of the body and acknowledged uploads. An HTTP/2 download can report positive payload and zero completed transfers when the phase stops an active stream.

## Estimated RPM

The loaded probe uses a connection carrying load. The foreign probe uses a newly established connection and includes connection setup. Probes use the earlier of `-timeout` and the load phase deadline. HTTP/3 gives probes higher priority than bulk downloads and uses shorter load responses. Compare RPM runs within the same protocol. The CLI drops the slowest 5% from each probe series, converts each trimmed mean to RPM (`60000 / mean milliseconds`), and averages the two rates. Parallel mode reports one estimate during simultaneous load. Serial mode reports one estimate per measured direction. A result with insufficient valid probe pairs has no RPM estimate.

The estimates reflect the CLI's bounded payload and time windows. Apple's native `networkQuality` has its own load generation, stability decisions, and handshake measurements. The Apple results are independent of Cloudflare's phase percentiles, WebRTC message loss, and NQS.

[Network Quality server contract](https://github.com/network-quality/server/blob/main/SERVER_SPEC.md) | [IETF responsiveness draft](https://datatracker.ietf.org/doc/html/draft-ietf-ippm-responsiveness#section-5.3)
