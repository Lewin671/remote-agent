# Client lists & config shared contract, version 1

`vectors.json` is the shared, manually specified oracle for `clientcore/domain/lists`
and `clientcore/domain/outcome`.

Inputs use protobuf JSON (numeric or symbolic enums, decimal strings for 64-bit
integers) decoded through `protojson` into `gen/remoteagent` messages and passed
into `clientcore`.

Calendar grouping tests pass `LocalCalendar` with explicit `utc_offset_minutes`
(e.g. `480` for `Asia/Shanghai`) or explicit local midnight boundaries
(`today_start_ms`, `yesterday_start_ms`, `week_start_ms`) so list grouping stays
independent of `time/tzdata`.

Run from the repository root:

```sh
(cd clientcore && go test ./domain/lists/ ./domain/outcome/ ./corebind/)
```
