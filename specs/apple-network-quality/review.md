# Apple Network Quality review and validation

## Design review

The English plan and diagram translate the reviewed design. The following hashes identify the original frozen candidates. The integration was rated medium risk and reviewed by an independent Anthropic model, `magpie/claude/claude-opus-5-5`, using the OMP `review-repo` profile.

| Revision | Round | Original plan SHA256 | Original diagram SHA256 | Result |
| --- | --- | --- | --- | --- |
| r1 | 1 | `27272b151bf06c01cb250c7c6d9fe7a5a9887e432f00afc25f4939aaca2e38f1` | `cac88be90e3184648fcd176e0e42aa93c480684d13b8ae145aebcb87a7d16445` | `REVISE`, eight findings, one blocking |
| r2 | 2 | `d8bb503069f29f3d3de451e9e6e1461cf5d4f97b34a20276604e4f0b0d60ae7f` | `d6e51c3afa56c12814b6b87bc511b6b87f52e11630f1a2031067d5e28c040fdc` | `PASS_WITH_NOTES`, five findings, none blocking |

The English edition has plan SHA256 `0db0e1434299083d94694edd03f7c3a3eb47949411922216634c3b22d21a44bb` and diagram SHA256 `4562603280c997cd02e3fb779b1bd8020e00bcad240f1538f5bfa2c53b856296`.

The round validator checked each candidate hash, revision, round, and model family. Round two also checked the change against the preceding candidate.

| Finding | Disposition |
| --- | --- |
| R1 F-001, release approval and identity | Set separate human decisions for implementation and release, and verified the `fun-ed` account. |
| R1 F-002, flags and timeouts | Added the flag matrix and clarified how request and phase deadlines interact. |
| R1 F-003, load and counting | Specified connection counts, payload, timing, and probe pairs. |
| R1 F-004, traffic caps | Documented directional and total limits and excluded transport overhead. |
| R1 F-005, platform checks | Added live and build verification for the target platforms. |
| R1 F-006, measurement documentation | Added an Apple methodology reference in the repository guidelines. |
| R1 F-007, dependency refresh | Committed the regular dependency updates separately. |
| R1 F-008, external service | Documented that Apple controls endpoint availability. |
| R2 F-001, sing-box license | The upstream `testing` branch is GPL-3.0-or-later. The English translation corrects the pkg.go.dev label quoted in the original. [Upstream license](https://github.com/SagerNet/sing-box/blob/testing/LICENSE) |
| R2 F-002, RPM aggregation | Retained the mean of foreign and loaded RPM, as shown in the draft. This CLI uses the full foreign round trip as an approximation. [Formula](https://datatracker.ietf.org/doc/html/draft-ietf-ippm-responsiveness#section-5.3.1.1) |
| R2 F-003, unrelated updates | The dependency refresh was requested and committed separately. |
| R2 F-004, validation traffic | The maintainer limited the total public validation traffic to 1 GB. |
| R2 F-005, Windows runtime | The release owner accepted the gap after the Windows amd64 cross-build passed. |

## Implementation review

The implementation was produced in an isolated worktree. The independent reviewer used fresh OMP sessions and the read-only review profile.

| Revision | Source manifest SHA256 | Result |
| --- | --- | --- |
| impl1 | `51f617b127b64825526d3aab46c32dee30ffbba4ef0991999ccfda4d0c670a3e` | `REVISE`. An incoming User-Agent requirement changed source during the review, and fixed-size uploads lost results on slow links. The next round used an isolated snapshot. |
| impl2 | `2055a945704a400d4d3ef90308bf220e3b64e0ff0bebbbbfd1ef31da322e5760` | `REVISE`. A fixed one-second probe cutoff dropped slow responses. |
| impl3 | `e77b0a932d4877c84d169b6c604ecb95b785ef3ab34fb26486772e577d93fea8` | `PASS_WITH_NOTES`, four findings, none blocking. The round validator matched the manifest, round, and independent model family. |

| Finding | Disposition |
| --- | --- |
| Impl1 F-001, mutable review source | Subsequent rounds reviewed isolated source snapshots whose file hashes were recorded before dispatch. |
| Impl1 F-002, slow uploads | Start with 256 KiB POSTs and ramp to 4 MiB. An acknowledged transfer on a throttled fixture now produces throughput. |
| Impl1 F-003, request deadline | Restart a download that has delivered payload when its own deadline expires within an active phase. A fixture exercises the restart. |
| Impl1 F-004, idle timing | Start the small idle request timer after establishing the connection. Retain setup in the foreign RPM probe. |
| Impl1 F-005, QUIC addresses | Try additional resolved addresses within the same request deadline and continue to require h3. |
| Impl1 F-006, User-Agent | Use the requested Chrome 159 string. Verify it on h2 and h3 fixtures. |
| Impl1 F-007, loaded probe direction | Rotate among active connections and check overlap when the probe headers are written. |
| Impl1 F-008, TLS minimum | Require TLS 1.3 and document it. |
| Impl1 F-009, indirect version | `go mod graph` confirmed that `charm.land/bubbles/v2@v2.2.2` requires the selected `uniseg` pseudo-version. |
| Impl2 F-001, slow probe rejection | Use the request timeout and remaining phase time. A 1.1-second fixture produces RPM below 60 and passes under the race detector. |
| Impl2 F-002, Range downloads | Documented the observed reason for 2 MiB ranges. Apple acknowledged ranges over h3 and both CDN validation hosts measured download RPM after the change. |
| Impl2 F-003, RPM comparability | Documented that different transport scheduling means comparisons should use the same protocol. |
| Impl2 F-004, address racing | Sequential fallback is bounded by the request deadline. The extra one-second probe cap was removed. Parallel address racing remains outside this change. |
| Impl2 F-005, completed transfers | Documented how a streaming download can report positive payload and zero completed transfers. |
| Impl3 F-001, changelog | Updated the published `0.3.0` entry with the actual provider, flags, output, and QUIC version. |
| Impl3 F-002, QUIC handshake cutoff | Documented the two-second idle handshake timeout with multiple resolved addresses. |
| Impl3 F-003, throughput comparability | Documented the extra requests and recommended comparing throughput within the same protocol. |
| Impl3 F-004, fixture scope | The existing fixture verifies h3 and load overlap, and the CDN checks verified HTTP 206 and repeated completed transfers with the 2 MiB ranges. Multi-address fallback has no isolated fixture. |

## Validation and approval

Go 1.26 formatting, unit and integration tests, race tests, vet, lint, module verification, and CGO-disabled build passed. The five release targets cross-compiled. macOS and Linux arm64 builds also passed the offline CLI smoke tests. Windows runtime was unavailable in this environment.

Apple CDN validation used reduced payload limits on macOS arm64 and in a Linux arm64 container. The sum of interface and container counters, including retries and targeted diagnosis, was 945,484,390 bytes. The macOS counters can include other traffic during the measurement window.

| Platform | Mode | Result |
| --- | --- | --- |
| macOS arm64 | h2 parallel | An earlier build exited 0 with both throughputs, idle latency, and RPM. |
| macOS arm64 | h3 serial | Exited 0 with both throughputs and both directional RPM estimates. |
| Linux arm64 | h2 parallel | Both throughputs and idle latency were available. The reduced payload allowance produced too few eligible probes, so RPM was omitted and exit status was 1. |
| Linux arm64 | h3 serial | Exited 0 with both throughputs and both directional RPM estimates. The container UDP receive buffer was below quic-go's recommendation. |

The h3 runs above validated the Range change. Slow probe handling was subsequently verified with the local fixture. The maintainer approved the implementation, the 1 GB public traffic limit, and publication to `fun-ed/master` as `fun-ed` with tag `v0.3.0`, subject to successful independent implementation review. Release approval includes the Linux h2 RPM and Windows runtime gaps.
