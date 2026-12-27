# P034 test and acceptance report

2026-12-28 Asia/Shanghai, code/offline evidence only.

| Gate | Result and evidence |
|--|--|
| P034 source and duplicate check | PASS, records in sources-and-dedup.md. Free read-only baseline; no control. |
| SDK dependency integrity | PASS, `go mod verify`, exact pinned v1.1.0 lockfile; Kit service-go upstream commit 432df3714ec7e8718b458be5a1629ce65c58633a |
| Decoder and field mapping | PASS, full JSON synthetic fixture + delta, unit conversion ms/A/Wh/kWh, explicit zero vs absent/null, malformed types/number overflow, state/vehicle enum and firmware versions; no RFID leakage |
| SDK HTTP contract | PASS, httptest SDK real /health /form/config and /plugin/device/list (original identity, page 2 empty, no credential/serial leak), unsupported write refused |
| Network and credentials | PASS, Basic authentication, wrong credential fails without leak; CIDR fail-closed; host validation, no redirect, untrusted TLS refused |
| Binding lifecycle | PASS, SDK actual PlatformClient against local mock `/api/v1/plugin/service/access/list`, runtime identity, namespaced platform ID separated from discovery, device credentials scoped, malicious per-device host/password ignored, real local fake WebSocket full + delta, failure/offline/recovery, serial change rejection, credential rotation and unbind no further publish |
| MQTT wire | PASS, isolated local real Mosquitto on a fresh loopback port, QoS1 subscriber confirms actual telemetry with 3680 W/16 A and online status; anonymous lab broker is not a ThingsPanel managed ACL test |
| Static checks and builds | PASS, Go 1.26.2 on darwin/arm64, `go test -race -count=1 -v ./...`, `go vet ./...`, `go mod verify`, linux/amd64 and arm64 static ELF cross builds. |
| Native standalone process | PASS, built Go binary with actual SDK /health returned serviceIdentifier=openevse-local, status=ok; actual /form/config included password and wss. Dedicated ephemeral loopback only. |
| User requested actual official ThingsPanel 1.4.10 | NOT RUN for P034. Need official Linux isolated stack, signed local catalog, official Agent enabled, tenant create/discover/bind, exact current/history/online and unbind; actual installation status, image and sanitized proof retained. |
| Physical hardware | NOT RUN, no actual OpenEVSE serial/device or credentials available. Simulator is synthetic, firmware and vendor API use facts, not captured manufacturer measurements. |
| Release and market | NOT published. Local repo first-party license decision and final SDK scope verification, genuine multiarch image ID/registry digest, independent ordinary publisher/admin accounts and platform test required. |

Failure policy: no control methods, credentials never logged, no publishing on unsupported firmware, malformed first/delta frame, unexpected serial, disallowed network or auth error; retry with capped exponential delay. No real equipment tested.
