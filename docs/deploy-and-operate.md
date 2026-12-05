# Deploy and operate


Provisioning reconciles provider servers by Ship ownership metadata, writes local host facts, waits for SSH, installs Docker prerequisites, uploads the local `ship` binary, and enables the Ship agent service. It does not delete extra servers during apply; cleanup is an explicit decommission command. Run `ship provision plan ENV` first: it lists each host as `create`, `exists`, `pinned`, `conflict`, or `extra` and says how many servers apply would create. Add `--refresh` to check against the provider; without it the plan is based on local host facts and only estimates. Apply checks pins and host names against a read-only provider listing before any provider change, and creates nothing if any check fails. Apply never creates or replaces a host [pinned by address](configuration/README.md#pinning-hosts-by-address).

The `ship-agent` systemd unit is an install marker, not a daemon: agent RPC is served on demand by execing `ship agent rpc` over each SSH session, so the unit is `Type=oneshot` and shows `active (exited)`. Hosts set up before v0.5.0 have an older unit that restart-loops (`ship agent run` exits immediately by design); rerun `ship agent install ENV` to rewrite and re-enable it.

```bash
ship provision plan production
ship provision apply production --yes
ship --dry-run agent install production
ship agent install production
ship version production
ship --dry-run agent upgrade production
ship agent upgrade production
```

To remove Ship-managed provider servers for an environment:

```bash
ship --dry-run provision decommission production
ship provision decommission production --yes
```

Migrate replaces the server behind one logical host while the host keeps its name and placement. Ship provisions a replacement from the current pool settings, bootstraps the agent, takes fresh backups of accessories placed on the host and restores them on the replacement, restarts the host's service replicas from the current release with health checks, updates ingress upstreams, then stops workloads on the old server and deletes it. Because the replacement is built from the config you have now, editing the pool's `size` (or `location`, or `image`) first and then migrating each host is how you vertically scale or relocate a pool one server at a time.

```bash
ship --dry-run migrate production web-1
ship migrate production web-1 --yes
ship migrate production data-1 --yes --keep-server
ship migrate production data-1 --yes --artifact postgres=./postgres.backup
```

Replacement servers get a unique provider-level name (`web-1-m<timestamp>`) plus a `host=web-1` label, and `ship provision apply` matches servers by that label, so reconciliation stays idempotent after a migration. Notes:

- Migrate needs a provider that can create servers. For inventory-backed hosts (manual, Terraform, Pulumi, Ansible, SSH config), update the inventory to swap the server, run `ship deploy` to converge placement, and use `ship accessory failover` to move accessory data.
- Accessories placed on the host must have `backup.command` and `backup.restore_command` configured; writes that land between the backup and the cutover are not carried over, so enable `ship maintenance enable` first when that matters. `--artifact NAME=PATH` restores from a local artifact instead of taking a fresh backup.
- Service volume data is not migrated; only accessory data moves via backup/restore.
- Ship manages no DNS. If the host serves ingress, point DNS records at the replacement address printed at the end, or run `ship ingress dns ENV` to list them.
- A Hetzner host with a pinned Primary IP cannot be migrated, because the old server holds the address while the replacement is created. Delete the old server and run `ship provision apply`; see [Hetzner Primary IPs](configuration/providers/hetzner.md#stable-ingress-ip-primary-ips).
- `--keep-server` stops workloads on the old server but leaves it in your provider account; `ship provision apply` reports it as extra until you delete it.
- If the host is [pinned by address](configuration/README.md#pinning-hosts-by-address), update `hosts.pools.<pool>.pin` to the replacement address after the migration. Ship reports a pin that disagrees with the host facts and refuses to provision until it matches.

Deploy builds or resolves service images, writes release state, ensures configured accessories are running, rolls services through the SSH-framed agent, runs health checks, and promotes only healthy releases. Accessory ensure is conservative: an already-running accessory is left in place, while a missing or stopped accessory is created before release commands and service rollout. If an accessory is created or explicitly redeployed, Ship restarts current-release service containers so database or Redis clients reconnect to the current container address.

```bash
ship --dry-run deploy production
ship deploy production
ship promote staging production
ship status production
ship hosts production
ship version production
ship agent upgrade production --json
ship ps production
ship health production
ship maintenance status production
ship inspect production
ship support production --json
ship events production
ship releases production
ship restart production web --replica 1
ship logs production web --replica 1 --lines 200
ship accessory logs production postgres --lines 200
ship exec production web --replica 1 -- bin/rails db:migrate
ship accessory exec production postgres -- psql -c 'select 1'
ship prune production
ship lock production --message "database maintenance"
ship unlock production
```

Tune service rollout behavior with `services.<service>.rolling`. Ship supports surge and unavailable limits, health retry pacing, drain waits, and canary gates. `canary_pause_seconds` pauses the rollout after the first new replica passes health checks; set `canary_replicas` to require a larger first batch before the pause. Ingress promotion still happens only after the full rollout succeeds.

```yaml
services:
  web:
    rolling:
      max_surge: 1
      max_unavailable: 0
      canary_replicas: 1
      canary_pause_seconds: 60
      health_retries: 5
      health_interval_seconds: 3
      drain_timeout_seconds: 10
```

Each release stores a hash of the resolved `ship.yml` environment config. `ship status` and `ship inspect --json` report config drift when the current config differs from the config that produced the deployed release, so operators can spot undeployed changes before chasing container drift. When local `.ship/` state is missing or stale, `ship status` asks the remote agents for their current release state and uses it when reachable hosts agree; this keeps ephemeral CI runners from making healthy remote releases look like wrong-release drift.

`ship ps ENV` lists observed Ship-managed service, ingress, and accessory containers for the desired placement. Use `--all` to include extra old or wrong-release containers, `--service NAME` to narrow the view, and `--json` for automation.

`ship hosts ENV` lists logical hosts, pools, SSH users, contact addresses, and SSH overrides from the same resolved inventory deploys use. Use `--json` for inventory exports or automation that needs to know where Ship will connect.

`ship version` prints the local Ship binary version and supported agent protocol range. `ship version ENV` also asks every resolved host agent for its version, protocol, Docker readiness, state directory, and supported RPC methods; use `--json` for fleet audits and upgrade checks.

`ship agent upgrade ENV` uploads a host-compatible Ship binary through the SSH-framed agent RPC, verifies the SHA-256 checksum, and records upgrade events per host. Ship obtains the host binary by trying, in order: the local CLI binary (when its platform matches the host), a cross-compile (only when run inside the `github.com/watzon/ship` source tree with Go installed), and a download of this version's `ship_<version>_<os>_<arch>.tar.gz` from GitHub Releases — verified against the release's `checksums.txt` and checked to actually be an executable for the host platform before anything touches the server. A strategy failing never aborts the ones after it; if all fail, the error lists each attempt with its reason and ends with a single `Fix:` command to run. Because the download uses the CLI's own version, only run agent installs/upgrades from a version with published release assets — check with `ship release check vX.Y.Z` before pinning in CI. Use `--dry-run` to preview the target path and digest, and `--json` for upgrade reports.

`ship health ENV [SERVICE]` runs the configured command or HTTP health checks against the current release without deploying. Use `--replica N` to check one placed service replica and `--json` for monitors or incident tooling. `ship health`, `ship logs`, `ship restart`, and `ship exec` all accept SERVICE as a bare service name from `ship.yml`, the `service.N` shorthand shown in `ship ps` output (e.g. `web.2`), or a full container name copied from `ship ps`.

`ship support ENV` collects a redacted incident bundle with resolved config, host inventory, doctor checks, observed status, recent releases, accessories, and recent events. Use `--json` for the complete artifact, and tune noisy sections with `--events-limit` and `--releases-limit`.

`ship maintenance enable ENV` replaces ingress routing with a generated Caddy 503 page for all configured ingress domains; `ship maintenance disable ENV` restores normal ingress from the current config. Deploys preserve an enabled maintenance page, so traffic returns only through an explicit disable. Use `--message` to customize the body and `ship maintenance status ENV --json` for automation.

`ship logs ENV SERVICE` reads logs from the current release by default. Use `--release RELEASE_ID` to inspect a specific release container, or `--failed` to fetch logs for the newest failed release that included the service. `ship accessory logs ENV NAME` reads logs from the persisted accessory container after checking saved placement and observed topology; use `--lines`, `--follow`, and `--json` the same way as service logs.

Managed Caddy ingress publishes TCP 80, TCP 443, and UDP 443. UDP 443 enables HTTP/3/QUIC for clients that support it, while browsers fall back to HTTP/2 or HTTP/1.1 when QUIC is unavailable. Ship-managed firewalls and security groups open UDP 443 alongside HTTP/HTTPS; when you use an external firewall, open UDP 443 yourself for HTTP/3.

Managed Caddy ingress can also serve redirect-only domains. This is useful for canonical `www` to apex redirects, renamed products, or legacy domains that should keep their paths and query strings:

```yaml
services:
  web:
    ingress:
      domains: [example.com]
      redirects:
        - from: [www.example.com, old.example.com]
          to: https://example.com
          code: 308
```

Ingress domains (`services.<service>.ingress.domains` and `ingress.redirects[].from`) must be bare DNS names. Ship rejects URLs with a scheme, ports, paths, queries, fragments, IP addresses, empty DNS labels, and whitespace. Wildcards are rejected too, except one leading `*.` label in `domains` of a service with on-demand TLS, or in any service when `ingress.caddy.dns_challenge` is set (see below); redirects never accept wildcards. A domain may appear only once across all services, proxied domains, and redirect sources; the comparison ignores case and a trailing dot (`Example.COM` and `example.com.` collide). Ship keeps and emits the spelling you configured.

Redirects preserve the original URI by default, so `/pricing?ref=old` becomes `https://example.com/pricing?ref=old`. Set `preserve_uri: false` for landing-page redirects that should always go to the exact `to` URL.

Managed Caddy ingress also protects live traffic after deploy. Ship enables passive upstream failure quarantine by default, and when a service defines `health.http`, the generated reverse proxy performs active background checks with the same path so unhealthy replicas are pulled out of load balancing until they recover. Tune or disable this per service with `services.<service>.ingress.health`:

```yaml
services:
  web:
    health:
      http: /up
    ingress:
      domains: [example.com]
      health:
        interval_seconds: 10
        timeout_seconds: 3
        fails: 2
        passes: 1
        try_duration_seconds: 5
        passive_fail_duration_seconds: 30
        passive_max_fails: 1
        unhealthy_status: [5xx]
```

Use `ingress.health.path` to check a different proxy-only endpoint, or `ingress.health.enabled: false` to omit Ship-managed proxy health directives for that service.

When Caddy ingress is co-located on the same Docker host as a single ingressed service replica, Ship points Caddy at the service's Docker network alias, for example `web:3000`. Dedicated ingress hosts use the target host contact address instead. This keeps single-host deployments from accidentally routing through SSH host aliases that may resolve to loopback addresses inside the Caddy container.

Set root `logging` defaults, or `services.<service>.logging` overrides, to pass Docker logging driver settings to service containers and release one-offs. This is useful for disk-safe rotation with `json-file` or for routing logs to drivers such as `local`, `journald`, `fluentd`, or `awslogs`.

```yaml
logging:
  driver: json-file
  options:
    max-size: 10m
    max-file: "3"

services:
  web:
    logging:
      options:
        tag: "{{.Name}}"
```

Use `services.<service>.image.cache_from` and `cache_to` to opt into Docker BuildKit external caches for faster repeat deploys and CI builds. Add `image.secrets` and `image.ssh` when builds need private package registries or Git dependencies without baking credentials into image layers. Set `image.sbom` or `image.provenance` to publish Buildx attestations alongside the image for supply-chain audits.

When cache, secret, or SSH fields are set, Ship uses `docker buildx build --load` and then pushes the image through the normal deploy flow. When SBOM or provenance is enabled, Ship uses `docker buildx build --push` so the registry receives the attestation metadata, then skips the separate `docker push`:

```yaml
services:
  web:
    image:
      build: .
      tags:
        - latest
        - production
      builder: ship-cloud
      platforms:
        - linux/amd64
        - linux/arm64
      pull: true
      no_cache_filter:
        - install
      cache_from:
        - type=registry,ref=ghcr.io/acme/app:build-cache
      cache_to:
        - type=registry,ref=ghcr.io/acme/app:build-cache,mode=max
      secrets:
        - id=npm_token,env=NPM_TOKEN
        - id=bundle,src=.bundle/credentials
      ssh:
        - default
      sbom: true
      provenance: mode=max
```

Use `image.tags` to publish stable service-prefixed aliases alongside the immutable release tag. For service `web`, `tags: [latest, production]` publishes `repo:web-latest` and `repo:web-production`, while deploys still resolve and roll out the release-specific digest. Use `image.platform` for a single target platform. Use `image.platforms` for a multi-platform image; Ship publishes those builds directly with Buildx so the registry receives a multi-architecture manifest before deploy digest resolution. Set `image.builder` to an existing Buildx builder name, such as a Docker Build Cloud builder or an SSH-backed builder created with `docker buildx create`, when builds should run somewhere other than the default local builder. Set `image.pull: true` to refresh base images, `image.no_cache: true` for a fully fresh rebuild, or `image.no_cache_filter` to bypass cache only for named Dockerfile stages.

Cache entries use Docker's BuildKit cache backend syntax, so registry, GitHub Actions, local, and other BuildKit-supported cache exporters can be used where your Docker builder supports them. Build secrets are available in Dockerfiles with `RUN --mount=type=secret,id=npm_token ...`, and SSH mounts with `RUN --mount=type=ssh ...`. `sbom` and `provenance` accept either booleans or Docker Buildx option strings such as `generator=...` or `mode=max`.

For apps without a Dockerfile, set `services.<service>.image.buildpack` to build with Cloud Native Buildpacks through the local `pack` CLI. Ship still tags the image with the immutable release tag, supports `image.tags` aliases through `pack --tag`, resolves the final registry digest, and deploys that digest like any Docker-built image. Set `publish: true` to have `pack build --publish` write directly to the registry and skip Ship's separate `docker push`.

```yaml
services:
  web:
    image:
      build: .
      tags: [latest]
      buildpack:
        builder: paketobuildpacks/builder-jammy-base
        buildpacks:
          - paketo-buildpacks/nodejs
        env:
          BP_NODE_RUN_SCRIPTS: build
        descriptor: project.production.toml
        pull_policy: if-not-present
        publish: true
```

Buildpack mode is intentionally separate from Dockerfile/Buildx mode. Use `image.buildpack.builder` for the Buildpacks builder image; `image.builder` remains the Docker Buildx builder selector.

Use `services.<service>.volumes` to mount Docker volumes or existing host paths into service containers, restarts, and release one-offs. Specs use Docker `source:target[:mode]` syntax, so named volumes and bind mounts stay familiar:

```yaml
services:
  web:
    volumes:
      - uploads:/app/uploads
      - /srv/myapp/config:/app/config:ro
```

Use `services.<service>.ports` or `accessories.<name>.ports` for simple same-port TCP publishing such as `3000:3000`. Use `publish` for full Docker publish specs, including loopback-only ports, remapped ports, and UDP:

```yaml
services:
  web:
    ports: [3000]
    publish:
      - 127.0.0.1:8080:80
      - 5353:5353/udp

accessories:
  postgres:
    publish:
      - 127.0.0.1:15432:5432
```

`services.<service>.command` and `accessories.<name>.command` override the image's default `CMD`. Ship splits the string into exec-form argv the way `docker compose`'s string `command:` does — no shell, so no `&&`, pipes, redirects, globs, or `$VAR` expansion — and passes it straight through as the container's command, preserving the image's `ENTRYPOINT` and `PATH`. This matters for official images like `postgres` and `mysql`, whose entrypoint scripts only drop root when they recognize the first argument (e.g. `postgres`) and whose `PATH` is set via image `ENV`:

```yaml
accessories:
  postgres:
    command: postgres -c wal_level=logical -c max_wal_senders=10
```

If a command genuinely needs shell features, invoke a shell explicitly: `command: sh -c "foo && bar"`.

Use `services.<service>.resources` and `accessories.<name>.resources` to pass Docker CPU and memory constraints to service containers, restarts, release one-offs, and accessory containers. Supported fields are `cpus`, `memory`, `memory_reservation`, `memory_swap`, `cpu_shares`, `cpuset_cpus`, and `pids_limit`.

```yaml
services:
  worker:
    resources:
      cpus: "0.5"
      memory: 512m
      memory_reservation: 256m
      pids_limit: 256

accessories:
  postgres:
    resources:
      cpus: "2"
      memory: 2g
      memory_reservation: 1g
```

Use root `runtime`, `environments.<env>.runtime`, `services.<service>.runtime`, and `accessories.<name>.runtime` for Docker runtime security and kernel knobs. Root and environment runtime settings are applied as a shared baseline for every service and accessory; service or accessory settings can add list values, override scalar values, and override map keys. Boolean `true` values in the baseline enable that flag for every resolved container. Ship applies service runtime settings to long-running service containers, restarts, and release one-offs; accessory settings apply to accessory deploy and failover containers:

```yaml
runtime:
  read_only: true
  init: true
  security_opt:
    - no-new-privileges:true
  cap_drop: [NET_RAW]

environments:
  production:
    runtime:
      dns:
        - 1.1.1.1
      tmpfs:
        - /tmp:rw,size=64m

services:
  web:
    runtime:
      user: "1000:1000"
      workdir: /app
      stop_signal: SIGTERM
      stop_timeout_seconds: 30
      health_cmd: curl -fsS http://127.0.0.1:3000/up || exit 1
      health_interval: 10s
      health_timeout: 3s
      health_start_period: 20s
      health_retries: 3
      mounts:
        - type=bind,source=/srv/cache,target=/cache,readonly
      add_hosts:
        - host.docker.internal:host-gateway
      ulimits:
        - nofile=262144:262144

accessories:
  opensearch:
    runtime:
      entrypoint: /usr/local/bin/docker-entrypoint.sh
      no_healthcheck: true
      shm_size: 1g
      sysctls:
        vm.max_map_count: "262144"
      ulimits:
        - memlock=-1:-1
```

Supported runtime fields are `privileged`, `read_only`, `init`, `user`, `workdir`, `hostname`, `entrypoint`, `ipc`, `pid`, `cgroupns`, `stop_signal`, `stop_timeout_seconds`, `shm_size`, `gpus`, `no_healthcheck`, `health_cmd`, `health_interval`, `health_timeout`, `health_start_period`, `health_retries`, `cap_add`, `cap_drop`, `group_add`, `security_opt`, `sysctls`, `ulimits`, `mounts`, `add_hosts`, `dns`, `dns_search`, `dns_options`, `devices`, `device_cgroup_rules`, and `tmpfs`. Docker-native healthcheck fields make container state visible to Docker and host-level monitoring; Ship's deploy health gates still decide whether a release is promoted.

Use `services.<service>.labels` and `accessories.<name>.labels` to add Docker labels for observability, chargeback, backup agents, or external automation. Ship applies these labels to service containers, release one-offs, and accessory containers while reserving its own labels such as `project`, `environment`, `service`, `accessory`, `replica`, and `release`.

```yaml
services:
  web:
    labels:
      com.example.team: platform
      com.example.tier: frontend

accessories:
  postgres:
    labels:
      com.example.role: database
```

Ship creates and joins a per-environment Docker network on each host before starting service, release, accessory, or Caddy ingress containers. The default network name is `ship-<project>-<env>` with the Docker `bridge` driver, which gives co-located containers stable Docker DNS names without exposing accessory traffic publicly. Service containers get their service name as a network alias, and accessory containers get their accessory name as a network alias. Add `network_aliases` for compatibility names:

```yaml
docker:
  network:
    name: ship-production
    driver: bridge

services:
  web:
    network_aliases:
      - app

accessories:
  postgres:
    network_aliases:
      - database

environments:
  staging:
    docker:
      network:
        enabled: false
```

Configured network names cannot be Docker's built-in `bridge`, `host`, or `none` networks.

Long-running service, accessory, and Caddy ingress containers default to Docker `restart_policy: unless-stopped`, so they come back after host or Docker daemon restarts unless you intentionally stopped them. Override per service or accessory with `no`, `always`, `unless-stopped`, `on-failure`, or `on-failure:N`. Release commands remain one-off containers and do not inherit restart policies.

```yaml
services:
  web:
    restart_policy: unless-stopped
  worker:
    restart_policy: on-failure:5

accessories:
  postgres:
    restart_policy: always
```

Caddy ingress persists `/data` and `/config` in Docker named volumes by default so automatic HTTPS certificates, private keys, OCSP staples, and Caddy runtime state survive container replacement and host restarts. Ship derives deterministic names from the project and environment, or you can set explicit volume names:

```yaml
ingress:
  caddy:
    data_volume: ship-example-production-caddy-data
    config_volume: ship-example-production-caddy-config
```

Set `ingress.caddy.email` to give Caddy an ACME account email. Ship emits it in the Caddyfile's global options block (`{ email you@example.com }`) for normal ingress and maintenance pages alike; without it, no global block is written.

```yaml
ingress:
  caddy:
    email: ops@example.com
```

Changing `ingress.caddy.data_volume` on an environment that already runs Caddy points it at an empty volume: every certificate is issued again, which can hit ACME rate limits. `ship doctor` warns when the running Caddy container stores certificates in a different volume than the config now names.

**On-demand TLS for wildcard subdomains and customer domains.**

On-demand TLS lets one service serve hosts that are not listed in `ship.yml`, such as `{site}.platform.com` subdomains or customer domains pointed at your ingress by CNAME or A record. Caddy gets the certificate at the first TLS handshake for a new host, but only after your app approves the host:

```yaml
ingress:
  caddy:
    email: ops@platform.com
    on_demand_tls:
      ask:
        service: web
        path: /_fletch/tls/ask
        token_secret: SHIP_TLS_ASK_TOKEN   # optional, a Ship secret name

services:
  web:
    ports: [8080]
    ingress:
      domains:
        - platform.com
        - "*.platform.com"
      on_demand: true
```

Ship then generates:

- a global `on_demand_tls { ask http://127.0.0.1:5455/_fletch/tls/ask }` option. Ship never emits the deprecated `interval` and `burst` options; rate limiting belongs in the ask endpoint.
- a loopback-only site, `http://127.0.0.1:5455`, that load-balances the ask across the `ask.service` replicas. With `token_secret`, it adds an `X-Ship-Ask-Token` header read from Caddy's environment (`{env.SHIP_TLS_ASK_TOKEN}`); the token value never appears in the Caddyfile.
- one site block for the exact domains, one for the `*.` domains with `tls { on_demand }` (or `tls { dns ... }` with `dns_challenge`), and a catch-all `https://` block with `tls { on_demand }` for every other approved host.
- `@ask path /_fletch/tls/ask /_fletch/tls/ask/*` and `respond @ask 404` in every public site block, so the ask endpoint cannot be reached from the internet.

Caddy calls `GET <path>?domain=<host>`. Return 200 to allow a certificate and any other status to refuse it. Check the `X-Ship-Ask-Token` header when you set `token_secret`.

Ship resolves `token_secret` from the same secret sources as scoped service secrets, so `ship secrets render ENV`, deploys, and promotions fail when it is missing, and release records carry its digest. Deploys write it to a mode 0600 env file on the ingress host, and Caddy loads it with `--env-file`. Ship replaces the Caddy container on every ingress update, so a rotated token takes effect on the next deploy. Maintenance mode reuses the env file the last deploy wrote. Maintenance pages keep the same global options, ask site, wildcard, and catch-all blocks, so issued certificates stay in use while the app is down.

Ship validates on-demand TLS per environment:

- `on_demand: true` needs `ask.service` and `ask.path`. Ship never emits an on-demand site that Caddy would serve without asking.
- `ask.service` must exist in the environment and define `ports`. It must be the on-demand service, or run in the same pool with the same scale.
- `ask.path` must start with `/` and contain no whitespace, control characters, quotes, braces, `#`, `*`, `?`, or `\`. `token_secret` must be a secret name of letters, digits, and underscores.
- Only one service per environment may set `on_demand: true`.
- `*.example.com` in `domains` needs `on_demand: true` on that service or `ingress.caddy.dns_challenge`: exactly one leading `*.` label followed by a domain name, never bare `*`, `*.*.example.com`, `a.*.example.com`, or `*.com`.
- On-demand TLS needs a single ingress host. With several ingress hosts, each Caddy keeps its own certificates and ACME challenges race between hosts; shared certificate storage is not supported yet, so Ship refuses the config. `ship doctor` describes each environment's on-demand setup.

Environments can override any `on_demand_tls.ask` field, and `services.<name>.ingress.on_demand` accepts an explicit `false` to turn it off in one environment.

<a id="dns-records-for-ingress"></a>
**DNS records for ingress.** Ship manages no DNS, but `ship ingress dns ENV` prints the records to add:

```bash
ship ingress dns production
ship ingress dns production --cname-target sites.platform.com --json
```

- Every domain, `*.` wildcard domain, and redirect source gets an `A` record for each ingress host's IPv4 address, spelled as you configured it. The addresses come from the host facts that `ship provision apply` saves, or from `hosts.pools.<pool>.pin`. Ship refuses to guess when neither has an IP address.
- `AAAA` records appear when the host has an IPv6 address and are marked optional. Publish them only after HTTP and HTTPS reach Caddy over IPv6: ACME validation prefers IPv6 and fails when an `AAAA` record leads elsewhere. When the provider reports a network (Hetzner reports the server's /64), Ship uses its first address, `::1`.
- With on-demand TLS, the output adds the customer records: `CNAME <customer-subdomain> -> <cname-target>`, and `A <customer-apex> -> <ingress IPv4>` because a CNAME is not allowed at the apex. `--cname-target` names the host customers point their CNAMEs at, such as `sites.platform.com`, and Ship prints its `A` records too.
- A note warns when an ingress host's IPv4 is not static: a provider-created server without a Hetzner [Primary IP](configuration/providers/hetzner.md#stable-ingress-ip-primary-ips), Vultr `reserved_ipv4`, or OpenStack `floating_ip.address`. Replacing that server changes the address under every `A` record, including customers' apex records.
- `--json` returns the hosts, records, on-demand records, and notes for automation.

**DNS-01 wildcard certificates.**

With `ingress.caddy.dns_challenge`, Caddy gets one wildcard certificate for each `*.` domain through the ACME DNS-01 challenge instead of one on-demand certificate per subdomain. New subdomains are served at once and do not count against Let's Encrypt's per-domain limit. DNS-01 needs a [caddy-dns](https://github.com/caddy-dns) provider module, so Ship builds a Caddy image with it on each ingress host.

```yaml
ingress:
  caddy:
    dns_challenge:
      provider: cloudflare                       # github.com/caddy-dns/<provider>
      env:
        CF_API_TOKEN: secret:CLOUDFLARE_API_TOKEN

services:
  web:
    ports: [8080]
    ingress:
      domains:
        - platform.com
        - "*.platform.com"                       # no on_demand needed
```

Ship generates `tls { dns cloudflare {env.CF_API_TOKEN} }` in the `*.platform.com` site block. With exactly one `env` entry, Ship passes that variable as the provider's argument. With none or several, such as `route53` with `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, it emits `dns <provider>`, and the module reads its own variables from the environment; the provider's README names them.

- `provider` is the module name: lowercase letters, digits, `-`, and `_`.
- Each `env` key is a variable name in Caddy's container. Each value must name a Ship secret as `secret:<NAME>`; Ship rejects plaintext tokens in `ship.yml`. The key and the secret name may differ: above, Caddy sees `CF_API_TOKEN` holding the value of the `CLOUDFLARE_API_TOKEN` secret.
- Ship resolves these secrets from the same sources as the ask token, so deploys fail when one is missing. It writes them, with the ask token when on-demand TLS is on, to the 0600 `ingress-caddy` env file on the ingress hosts, and passes that file with `--env-file` to both `caddy validate` and the Caddy container: DNS modules check their credentials while the config loads. Release digests list them by the Caddy variable name, such as `ingress-caddy:CF_API_TOKEN`.
- `dns_challenge` is active only in an environment that has at least one `*.` domain. An environment that inherits it without wildcards needs no provider secrets and runs the stock image.
- Environments override `provider` and merge `env` by key.
- An `env` key equal to `on_demand_tls.ask.token_secret` must map to that same secret, since both are read from one variable.

Before it validates the Caddyfile, Ship asks each ingress host's agent for `ship-caddy-dns:<provider>-<hash>`. The hash is the first 12 hex digits of the SHA-256 of the build's Dockerfile:

```dockerfile
FROM caddy:2-builder AS builder
RUN xcaddy build --with github.com/caddy-dns/cloudflare

FROM caddy:2
COPY --from=builder /usr/bin/caddy /usr/bin/caddy
```

The final stage is `ingress.caddy.image`. Official version tags get the matching builder: `caddy:2.8.4` builds with `caddy:2.8.4-builder` and `caddy:2.8.4-alpine` with `caddy:2.8.4-builder-alpine`. Other images, digests, and tags like `latest` build with `caddy:2-builder`, so the Caddy binary comes from that builder. When the tag is missing, the agent runs `docker build` on the host, which needs outbound access to Docker Hub and the Go module proxy. When the tag is present, the host reuses it. The tag changes only when the base image, builder, or provider changes, so a floating tag such as `caddy:2` is not rebuilt when upstream moves, and the module stays at the version that was current at the first build. To pick up a newer Caddy or module, pin a new image tag or remove the cached tag on the host with `docker image rm`. `ship deploy` lists a `caddy-image` step in its plan, and `--dry-run` prints which hosts would build. Agents older than this release cannot build the image; the deploy stops and asks for `ship agent upgrade ENV`.

DNS-01 and on-demand TLS can be combined. Wildcard blocks then use `tls { dns ... }`, the `https://` catch-all keeps `tls { on_demand }` for customer domains, and every public block still returns 404 for the ask path.

`ship releases ENV` shows local release history newest-first, including current and rollback-target markers, release status, image digests, and config hashes. Current release pointers are tracked per environment, so staging deploys cannot disturb production rollback state. Use `--json` for automation or incident timelines. `ship releases diff ENV --from OLD --to NEW` compares two release records across config hash, service image digests, and secret digest names without exposing secret values; use `--json` for deployment review gates.

`ship promote SOURCE_ENV TARGET_ENV` creates a fresh target-environment release from the exact image digests recorded on the source environment's current release, or from `--release RELEASE_ID`. Promotion skips build and pre-build hooks, then uses the target environment's secrets, registry auth, release commands, rollout health checks, maintenance preservation, schedules, post-deploy hooks, and release-state sync. Use `--dry-run` to preview target ingress and secret readiness without touching hosts.

For automatic release-phase work such as database migrations, configure `services.<service>.release`. Ship runs the command once from the new image after secrets and registry auth are synced, but before the rollout starts; a failure marks the release failed and stops deployment.

```yaml
services:
  web:
    release:
      command: bin/rails db:migrate
      replica: 1
      timeout_seconds: 600
```

For local lifecycle gates, notifications, and smoke checks, configure `hooks.pre_deploy`, `hooks.pre_build`, `hooks.post_deploy`, and `hooks.deploy_failed` at the root or under an environment. Root hooks run before environment hooks. Hooks run from the `ship.yml` directory, record `deploy_hook` events, and receive `SHIP_PROJECT`, `SHIP_ENVIRONMENT`, `SHIP_HOOK`, `SHIP_RELEASE`, `SHIP_CONFIG`, `SHIP_CONFIG_DIR`, and, for `deploy_failed`, `SHIP_FAILURE`.

```yaml
hooks:
  pre_deploy:
    - ./scripts/check-freeze-window
  pre_build:
    - command: ./scripts/build-policy
      timeout_seconds: 30
      env:
        POLICY_MODE: strict
  post_deploy:
    - ./scripts/smoke-production
  deploy_failed:
    - ./scripts/notify-deploy-failed
```

For remote release notifications, configure `notifications.webhooks` at the root or under an environment. Root webhooks run before environment webhooks, notification failures are recorded as `notification` events without failing the deploy, and payloads include the project, environment, operation, status, release, message, image digests, and time. Use `url_env` for secret endpoints, custom `headers` for bearer tokens or routing keys, and `events` to filter delivery. Supported events are `deploy:succeeded`, `deploy:failed`, `promote:succeeded`, `promote:failed`, `rollback:succeeded`, and `rollback:failed`; use `*` or prefixes like `deploy:*` for broader subscriptions.

```yaml
notifications:
  webhooks:
    - url_env: SHIP_DEPLOY_WEBHOOK
      events: [deploy:*, promote:succeeded, rollback:failed]
      timeout_seconds: 5
      headers:
        X-Ship-Environment: production
```

`ship exec` runs the command inside the current release container over the SSH-framed agent. Use `--all` to run once per placed replica, `--replica N` for one replica, `--timeout SECONDS` for long-running migrations, and `--json` for structured output. `ship accessory exec ENV NAME -- COMMAND` runs inside the persisted accessory container after checking the saved placement and observed topology, which is useful for database shells, cache inspection, and one-off administrative commands.

`ship restart ENV [SERVICE]` recreates current-release service containers without building or promoting a new release. Use `--replica N` with a service to restart one placed replica; restart reuses deployed secret env-file paths and runs configured health checks before reporting success.

`ship lock ENV` prevents real deploys to that environment until `ship unlock ENV` clears the lock. Locked deploy attempts are recorded as blocked events. Use `ship deploy ENV --ignore-lock` only for an intentional operator override. Ship also takes a local operation lock around real deploy, rollback, and prune runs so two Ship processes cannot mutate the same environment at once.

Recurring service schedules are deploy-managed. Add `services.<service>.schedules.<name>` with a five-field cron expression and Ship syncs `/etc/cron.d/ship-<project>-<env>-*` on deploy so jobs point at the current release container:

```yaml
services:
  web:
    schedules:
      cleanup:
        cron: "17 * * * *"
        command: bin/rails cleanup
        replica: 1
        timeout_seconds: 300
```

Accessory backups can be scheduled the same way. Add `accessories.<name>.backup.schedule` and Ship syncs a cron file to the persisted accessory host on deploy. Scheduled backups require `backup.command` and a saved accessory placement; `ship deploy ENV` creates that placement when it auto-ensures the accessory, and `ship accessory deploy ENV NAME` can create or repair it explicitly. Add `backup.export_command` to copy the completed artifact to off-host storage such as S3, R2, B2, restic, or rclone remotes; Ship runs it with `SHIP_BACKUP_ARTIFACT` set and records the first output line as the exported artifact URI.

```yaml
accessories:
  postgres:
    backup:
      command: pg_dumpall
      export_command: 'aws s3 cp "$SHIP_BACKUP_ARTIFACT" s3://ship-backups/postgres/$(basename "$SHIP_BACKUP_ARTIFACT") && printf "s3://ship-backups/postgres/%s\n" "$(basename "$SHIP_BACKUP_ARTIFACT")"'
      export_timeout_seconds: 900
      artifact_dir: /var/lib/ship/backups
      schedule:
        cron: "13 3 * * *"
        timeout_seconds: 600
```

Accessories are auto-ensured by `ship deploy`, but the accessory commands remain the explicit day-2 interface. `ship accessory deploy` force-recreates the accessory container and then restarts current-release services so clients reconnect:

```bash
ship accessory deploy production postgres
ship accessory status production postgres
ship accessory backup production postgres
ship --dry-run accessory restore production postgres --artifact /var/lib/ship/backups/postgres-20260630T120000.000000000Z.backup
ship accessory restore production postgres --artifact /var/lib/ship/backups/postgres-20260630T120000.000000000Z.backup --yes
```


## Connect to a private container port

Use `proxy` to connect a local TCP client to one running service replica or accessory:

```bash
ship accessory proxy production postgres 15432:5432
ship proxy production web 18080:8080 --replica 2
ship proxy production web.2 18080:8080
ship --dry-run accessory proxy production postgres 15432:5432
```

Specify `LOCAL:REMOTE` with two TCP ports from 1 through 65535. `REMOTE` is the container port. Ship does not infer it from the image or configuration. The listener always binds to `127.0.0.1`; addresses, port ranges, and multiple mappings are not accepted.

Wait for the `listening on` message, then connect your client to the local address. For the Postgres example, use `127.0.0.1:15432`. Use the database's existing credentials and TLS settings. The proxy does not change database authentication.

Keep the command in the foreground. Press Ctrl-C to close the listener, active connections, and SSH processes. Each command accepts up to 64 concurrent connections, including connections still in setup. Each connection starts a separate SSH process. Use this access for interactive database and service work.

Services default to replica 1. Select another replica with `--replica N` or `service.N`. You can also use an exact container name from `ship ps production`. If two running releases match the same replica, use an exact container name to select one.

The session stays tied to the selected container instance and network endpoint. After a restart, replacement, or accessory failover, run the command again. Ship does not reconnect an established session to a new container.

The target must use the enabled Ship-managed Docker bridge network. Keep `docker.network` enabled with the `bridge` driver. If the host agent does not support proxy streams, upgrade it:

```bash
ship agent upgrade production
```

A container does not need `ports` or `publish` entries for proxy access. For a private-only database, omit both entries. Existing published ports stay published; the proxy reports a binding for the selected port and does not remove it. The command does not change ingress, firewall rules, or deployments.

Use `--dry-run` to validate the requested mapping and view candidate hosts without SSH calls or a local listener. Live container identity, agent support, and reachability checks remain pending until you run the command without `--dry-run`.
