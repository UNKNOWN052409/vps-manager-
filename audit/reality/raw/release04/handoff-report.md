# Release04 unsigned artifact handoff

Frozen 2026-12-07T18:02:38.245Z. Status: **ARTIFACTS_VALIDATED_COMPILE_EXIT_UNKNOWN**. Nine actual binaries, 98,465,585 bytes total, are retained in `dist/`. No builds were restarted during this resumption.

| Artifact | Bytes | SHA-256 | Original compiler exit |
| --- | ---: | --- | --- |
| fabric-linux-amd64 | 7692553 | fef122359c0ac5204dddcd332618c46ad551d28ceb1c10ae20f24d648f7556ce | unknown |
| fabric-linux-arm64 | 7078050 | ddd15274b588ce9ea4c946dd138b1c09eb50f27f453ecc1c87429308106b833d | unknown |
| fabric-darwin-amd64 | 7794576 | a5bcf34007547fb0c7100ab25b1cf4bbe404e1d4af1fcd212d86d0dcdcb1fd5e | unknown |
| fabric-darwin-arm64 | 7235906 | b90657275e56cd3c0d5a56837f4726f0340c14dbdfb90561651228aa1b4241a5 | unknown |
| fabric-windows-amd64.exe | 7927296 | 0d3b5e91692c0aa5479336da114a1871c03433fb2e15d711928f96802536e948 | unknown |
| nexus-server-linux-amd64 | 21979401 | 9c53f438c766fc5eda069ddc40893f2153079a302b3cabbfb80bc1d4c48f9761 | unknown |
| nexus-server-windows-amd64.exe | 22258688 | ae0b381f3d50c11d7aa8f41605bf519c717feaf1e40e66a377e61edaa1ac70ae | unknown |
| sentry-agent-linux-amd64 | 8634633 | 42c46634cc3f715c18f23a873e6901ad8aca08a66214908dcbc8b9343e619bd7 | unknown |
| sentry-agent-linux-arm64 | 7864482 | 6787dcfa9036245a44ef8e30983e66d0215af6afaa431470a73d5dd34c78b3d9 | unknown |

Retrieval handle `55826` exited 0. The final head and ten-worker observation found no related processes. All nine local size/hash/header/sidecar checks passed; all 12 remote checksum commands exited zero. Nine receipt hashes, 72 receipt log records, nine 752-file source maps, and the 277-file prior snapshot were verified.

The original node-11 Windows server build exited 1 because GOPROXY=off prevented fetching go-strftime v0.1.9. Its failed receipt and logs remain intact. The retained Windows server binary came from the already existing node-09 retry02; its compiler exit remains unknown. Earlier collector exits, eight matrix wait timeouts, 21 failed transfer attempts, partial head copies, and the 783,360-byte local partial are preserved.

This matches the nine-artifact matrix contract. **Unmodified scripts/release.sh was not invoked.** Formatting normalization, fixed dev/version time, worker dispatch, explicit environment and cache controls, and retry proxy use are documented in the JSON report. Original compiler exits were not reconstructed.

Source05 archive reference: `bb5b60199122cce9a5173d799f8d5d4ec66a613974736e4c6d55142445696362`. Independent formatting oracle: `888b8f335dc5e6ea5bbab583b86e9f61ca0758b84d7475f8fadd2f1a11d84292`. Compressed archive bytes were not rehashed during recovery. Go 1.26.3 tools, per-artifact flags and environments, source maps, cache paths and hashes are bound in the report and receipts.

Source05 does not certify current source07. The master owns source07 closure. No signing, deployment, publication, production source/config/credential or git writes were performed. Independent review by a different agent is pending after this handoff.

Raw manifest: `a7a28a7303578c20c3dc15b36452c50d7627b694b34be25e33d4e4bfb2596eae` (862 files, 249997144 bytes, 118 duplicate-content groups). JSON report: `32ae908194b336f487d61ed93413dc91243f907774cc55f6c68054e75e88e293`. The manifest exclusions cover report/seal digest cycles and the separate delivery envelope; all underlying release evidence is included.

The authorized Drive milestone uses the existing ms-sync helper and a release04-only target. Its post-freeze upload/check outcome is recorded in the seal and worker status. Full local raw logs are retained; no complete raw-log cloud upload is claimed.
