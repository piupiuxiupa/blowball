# Local Nacos SDK lifecycle patch

This directory is a local copy of `github.com/nacos-group/nacos-sdk-go/v2`
**v2.3.6**, selected by the root `go.mod` `replace` directive. It is not a new
upstream release and is used only by `pkg/configsource` for startup acquisition.
`LICENSE` and `NOTICE` are preserved. Upstream examples, including credential
sample files, and contributor/readme/CI metadata are omitted; source and tests are
otherwise kept to make the patch inspectable against the pinned release.

## Why the patch is required

v2.3.6 can install an in-flight reconnect after `CloseClient` has returned:
`RpcClient.reconnect` unconditionally stores the candidate and `RUNNING` even
when shutdown won while the server check was waiting. It can leave a live stream
and block forever sending a connection event after the event worker exited.
The same lifecycle code was present in upstream master
`v2.3.7-0.20261111025342-5ea972de16e3` when checked on 2026-11-16.

The patch is deliberately limited to shutdown and connection ownership:

- `common/remote/rpc/rpc_client.go`: serialize shutdown with candidate/state
  installation, reject and close late candidates, preserve terminal shutdown
  when a health check completes late, make notifications cancellation-aware,
  cancel/join startup, reconnect and stream workers, and avoid replacing
  `SHUTDOWN` with `UNHEALTHY` after a failed health check.
- `common/remote/rpc/grpc_client.go`: give the RPC client a cancelable lifetime;
  use it for server checks and bidirectional streams, clean up failed candidates,
  interrupt setup/retry delays, and join the stream receiver on shutdown.
- `common/remote/rpc/connection.go` and `grpc_connection.go`: synchronize the
  abandonment flag shared by reconnect and stream receivers.
- `clients/config_client/config_client.go`: cancel before RPC shutdown and let
  asynchronous listen notifications exit on cancellation. Blowball still never
  calls `ListenConfig`.

Authentication fail-fast, redirect rejection, snapshot blocking and safe error
messages remain in Blowball's `pkg/configsource`; they are not SDK patches.
The local module keeps upstream's `go 1.21` compatibility.

## Verification

Run from the **repository root**, so SDK tests use the application's resolved
Go/grpc dependencies rather than a separate upgraded module graph:

```bash
go test -race github.com/nacos-group/nacos-sdk-go/v2/common/remote/rpc -count=1
go test -race ./pkg/configsource/... -count=1
make test
make lint
make build-all
```

`lifecycle_patch_test.go` covers late reconnect, late health-check, canceled
notification and connection state; `connection_patch_test.go` covers the shared
abandonment flag. `pkg/configsource/nacos_lifecycle_test.go` drops the live Nacos
stream while a query is in flight, holds the reconnect server check, and verifies
`Load` cancels/closes its SDK lifetime with no surviving transport/goroutines.
The same application test was run against an isolated, unpatched v2.3.6 copy and
failed before the patch.

All service Docker dependency layers must copy this module before
`go mod download`. `officevers` does not import Nacos; its builder copies it only
to resolve the shared root module replacement.

## Updating or removing the patch

1. Compare an upstream candidate's connection install/shutdown and notification
   paths to this patch; a version number alone is not proof of a lifecycle fix.
2. Run the SDK lifecycle tests and the application held-reconnect/goleak test
   against that upstream version with the local `replace` removed in an isolated
   modfile. Do not change production dependency selection until those pass.
3. If upstream fully fixes the regression, update the root requirement, remove
   the replacement/copy and its builder COPY lines together, then rerun the
   repository test/vet/build commands. No business configuration migration is
   required.

Upstream v2.3.6 checksums for provenance:

- Module: `h1:yJFBWOKbNntdO+a703QShiqAefOFSY6myq+cbAbavFg=`
- go.mod: `h1:ygUBdt7eGeYBt6Lz2HO3wx7crKXk25Mp80568emGMWU=`
