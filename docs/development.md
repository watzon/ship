# Development


Run the full local verification used by CI before opening a pull request:

```bash
./scripts/ci-local.sh
```

The full gate requires a C compiler because it runs the Go race detector with cgo enabled.

For a faster inner loop while editing, run:

```bash
go test ./...
go build ./cmd/ship
```

The Phase 12 acceptance tests use fake Hetzner, fake Docker, and fake agents to verify the dry-run path and provision/deploy/scale/logs/status/recover/rollback workflow.

Optional read-only live Hetzner gate:

```bash
SHIP_LIVE_HETZNER=1 HCLOUD_TOKEN=... go test ./internal/cli -run TestLiveHetznerAcceptanceGate -count=1
```

Set `SHIP_LIVE_HETZNER_PROJECT` to override the label selector project. The live gate is skipped by default and does not create or destroy servers.

Optional destructive live Hetzner full-cycle gate:

```bash
SHIP_LIVE_HETZNER_DESTRUCTIVE=1 \
HCLOUD_TOKEN=... \
SHIP_LIVE_HETZNER_SSH_KEY=... \
SHIP_LIVE_HETZNER_REGISTRY=ttl.sh/your-public-test-repo \
go test ./internal/cli -run TestDestructiveLiveHetznerFullCycle -count=1
```

The destructive gate creates two servers, bootstraps agents, deploys the sample app, scales it, rolls back, and decommissions the servers. Use a disposable project name and a registry repository that the new hosts can pull from.

Optional local integrations, with no cloud credentials:

```bash
SHIP_LOCAL_REGISTRY_INTEGRATION=1 go test ./internal/docker -run TestLocalRegistryIntegrationBuildPushResolvePull -count=1
go test ./internal/ingress -run TestGeneratedCaddyfileValidatesWithCaddyBinary -count=1
SHIP_CADDY_ONDEMAND_INTEGRATION=1 go test ./internal/ingress -run TestCaddyOnDemandTLSIntegration -count=1 -v
SHIP_CADDY_DNS_BUILD_INTEGRATION=1 go test ./internal/ingress -run TestCaddyDNSImageBuildIntegration -count=1 -v
```

The registry test starts a local Docker `registry:2` container. The Caddy validation test runs when a local `caddy` binary is available. The on-demand TLS test runs Ship's generated Caddyfile in `caddy:2` against Pebble, `pebble-challtestsrv`, and a stub ask endpoint on a temporary Docker network. It checks that an approved host gets a certificate, a denied host causes no ACME order, and the ask path returns 404 on the public port. It removes its containers and network when it finishes. The DNS-01 build test builds `caddy-dns/cloudflare` into `caddy:2` through the agent's `ensure_image` RPC, checks that a second call reuses the image, and validates a generated `tls { dns cloudflare {env.CF_API_TOKEN} }` Caddyfile in it with a fake token; stock `caddy:2` must reject the same file. It removes the built image when it finishes.

## Test private container access

Run the optional proxy integration gate:

```bash
SHIP_PROXY_INTEGRATION=1 go test ./internal/cli -run TestProxyIntegration -count=1 -timeout 15m
```

The gate uses a disposable privileged Linux Docker fixture with SSH and a nested Docker daemon. It requires a running Docker engine, Go, `ssh`, and `ssh-keygen`. Docker must permit privileged containers. The fixture can run under Docker Desktop without routing from the host to container bridge addresses.

The test builds the local and Linux Ship binaries and pulls fixture images. The longer test timeout allows for image pulls and builds. It uses temporary SSH keys and known-hosts files, then removes its containers and temporary files. It needs no cloud credentials and does not use an existing deployment.

The gate exercises the CLI and remote agent through OpenSSH with an unpublished Postgres container and the HTTP service in `testdata/sample-app/`. A test client sends the SQL query, so `psql` is not required. Keep this gate separate from `go test ./...`, which does not require Docker. Record its result separately from the full local CI gate.

## Safety notes

Commands that can touch real infrastructure support the global `--dry-run` flag where mutation is possible. Provider and agent interactions are injectable in tests, so normal CI does not require Docker, SSH hosts, registry credentials, or cloud credentials.

Production use should start with `ship doctor`, `ship provision plan`, and `ship --dry-run deploy`.

## Sample app

`testdata/sample-app/` contains a tiny Dockerized Go app used by the acceptance tests:

- `Dockerfile`
- HTTP service command `/app/sample-app server` with `/up`
- worker command `/app/sample-app worker`
- healthcheck command `/app/sample-app healthcheck`
- optional `DATABASE_URL` accessory dependency signal

The normal test suite references this fixture without requiring Docker.
