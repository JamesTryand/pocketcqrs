# CLI reference

All commands are subcommands of the `pocketcqrs` binary (`go run . <cmd>`).
PocketBase's own commands (`serve`, `superuser`, `migrate`, ...) are
available too. Persistent PocketBase flags: `--dir` (data dir), `--http`
(listen address) for `serve`.

PocketCQRS flags (persistent, on every command):

| flag | default | meaning |
| --- | --- | --- |
| `--functionsDir` | `pb_functions` | directory with user-defined JS functions |
| `--tutorial` | `false` | register this repo's example domains (`task`, `order`), their projections, the fulfillment saga and their collections |
| `--cqrsAllowAnonymous` | `false` | dev: commands and `/api/fn` need no auth token (no actor metadata stamped) |
| `--cqrsStrictBoot` | `false` | abort startup when a JS decider fails validation (default: skip it and keep serving) |
| `--cqrsAllowOutboundHTTP` | `false` | expose `$http` to **event, cron and reactor** functions. Not to `//@trigger http` functions (request-driven, so unbounded concurrency), and never to deciders or projections |
| `--cqrsOutboundHost` | *(none)* | a hostname `$http` may call. Repeatable; deployment-wide, not per-function. **No entries permits nothing** |
| `--cqrsAllowPrivateOutbound` | `false` | dev/internal: let `$http` reach loopback and private ranges. Link-local (`169.254.0.0/16`, the metadata endpoint) stays blocked regardless |
| `--cqrsExternalCallerCollection` | *(none)* | name of a PocketBase auth collection whose authenticated records are external service integrations (e.g. `pocketcqrs-extensions`' `extcaller`), not end users or reactors — see [the Go guide](../go-guide.md) for the `"extcall:<name>"` actor shape this produces |
| `--cqrsRoleField` | `role` | the auth-record field holding a caller's role, which read models' access rules read (`@request.auth.role`). The `users` collection refuses it on self-registration and on a user's own update: only a superuser, or a command handled server-side, sets it. Match `schema import --roleField` |
| `--cqrsSubjectField` | *(none: the record's `id`)* | the auth-record field holding a caller's own id, where it is not the record's: what read rules compare (`selfAccess`, `grantsAccess`), what ownership compares, and the `actor` a command is recorded as. A caller whose record has none owns nothing, and their commands are recorded as `<collection>:<record id>`. Locked on `users` the same way; on an auth collection of your own, let only the server set it. Match `schema import --subjectField`. Changing it on a program with a history changes who its callers are |
| `--cqrsSignInIssuer` | *(none)* | an OpenID Connect server whose access tokens sign a caller in here, passed on by a frontend: its issuer, exactly as its tokens name it, `https` (see [Signed in elsewhere](#signed-in-elsewhere-passed-on-by-a-frontend)) |
| `--cqrsSignInAudience` | *(none)* | the application those tokens must be for: a frontend's client id. Repeatable. Required with the issuer |
| `--cqrsSignInRole` | *(none)* | the role everyone who signs in that way has. Required with the issuer |
| `--cqrsSchemaDefaultRule` | *(none, = `public`)* | default `ListRule`/`ViewRule` for newly created `//@schema` collections: `public`, `authenticated`, or a raw PocketBase rule expression. A [`//@rule <collection> <value>`](directives.md#rule-collection-value) directive overrides this per collection. Writes stay write-guarded either way. Existing collections follow the declared rule on every boot and reload |
| `--cqrsSelfAddr` | `127.0.0.1:8090` | this node's own `--http` listen address, used only for the Microsoft/Entra sign-in callback's internal exchange call (see below). Must match `--http` (or wherever this node actually listens) for that flow to work — an explicit, operator-supplied value, deliberately not derived from the incoming request |

Outbound HTTP is off unless asked for, and asking for it takes two flags —
enabling it with no `--cqrsOutboundHost` refuses every call and warns at boot.

```
pocketcqrs serve \
  --cqrsAllowOutboundHTTP \
  --cqrsOutboundHost api.stripe.com \
  --cqrsOutboundHost hooks.slack.com
```

See [the JS guide](../js-guide.md#calling-out-http-event-cron-and-reactor-functions) for the
binding and the bounds it enforces.

## serve

```sh
pocketcqrs serve [--http 127.0.0.1:8090] [--dir pb_data] [--tutorial]
```

Boots the platform and serves HTTP: PocketBase API + admin UI (`/_`), the
[gateway routes](gateway.md), the consumers engine, cron jobs. Bootstrap
applies app migrations, validates JS deciders, reconciles JS projection
schemas and starts catch-up from the event log.

**Without `--tutorial` the platform registers nothing of its own**: no
aggregates, no Go projections, no collections beyond PocketBase's own and
whatever your JS projections declare. The example migrations are not
registered either, so their collections are never created — and because an
unregistered migration is also never *recorded*, turning the flag back on
later still creates them. The switch works in both directions.

Two consequences worth knowing:

- The names `task` and `order` are free for your own JS deciders. With
  `--tutorial` they are taken, and a colliding JS decider is refused.
- If a previous run *did* create the example collections, they stay behind
  when you drop the flag. They keep their write-guard rather than silently
  becoming writable, and boot logs a warning naming them.

### Node identity

Every node has a `node_id` that survives restarts and tells apart several
nodes on one machine (the cross-stack node-identity contract, 1.0 — dotnetcqrs
follows the same rules). `serve` resolves it once, before listening, and logs
it:

```
node identity: node_id=0192b5c4-7e1a-7c3e-9f00-5b2d8a1c4e77 identity=persistent instance="Acme" host=node-3 role=writer started_at=2026-09-27T01:40:12.345Z
```

| flag / env | default | meaning |
| --- | --- | --- |
| `--cqrsNodeId` / `CQRS_NODE_ID` | *(none)* | an id assigned by an orchestrator (the flag defaults to the env var). Wins over the stored id and never touches `node-id`; `identity=assigned`. Must match `^[A-Za-z0-9_-]{1,64}$` or the node refuses to start |
| `--cqrsInstance` / `CQRS_INSTANCE` | *(the application name)* | the `instance` identity reports (the flag defaults to the env var). Same format as `node_id`, or the node refuses to start |

Without an assignment the id lives in `<dir>/node-id` (`pb_data/node-id`),
generated as a UUIDv7 on first boot and read back afterwards
(`identity=persistent`). The data dir is node-local — only `events.db` is
ever replicated — so a secondary never inherits the master's id.

- **A container without a durable `pb_data` volume must set `CQRS_NODE_ID`.**
  The node cannot tell that its data dir will vanish: it writes `node-id`,
  reports `persistent`, and comes back as a new node after every restart.
- If `node-id` can't be written, the id is `ephemeral` (this process only) and
  a warning is logged. If `node-id` exists but is empty, invalid or
  unreadable, the id is also `ephemeral`, an error is logged on every boot,
  and **the file is never overwritten** — remove or fix it by hand.
- Copying a data dir copies its id; a monitor should flag one `node_id` seen
  on two hosts at once.
- `instance` is `--cqrsInstance`/`CQRS_INSTANCE` if set, else the PocketBase
  application name (Settings → Application name, "Acme" until renamed);
  `host` is `unknown`, with a warning, if the hostname can't be read;
  `role` is `writer` for `--cqrsRole master`, `reader` for
  `secondary`; `started_at` is process start, so it changes on every restart
  while `node_id` does not.

### Ops port (health and telemetry)

`serve` binds an **ops port** before anything else, per the cross-stack health/telemetry contract
(identical to dotnetcqrs), so a booting node answers instead of refusing connections:

| Flag / env | Default | Meaning |
|---|---|---|
| `--cqrsOpsPort` / `CQRS_OPS_PORT` | `10056` (provisional) | the ops port (the flag defaults to the env var). A value outside 0-65535, or a port already taken, stops the node from starting. |
| `--cqrsOpsBind` / `CQRS_OPS_BIND` | every interface | the address it binds. A real node needs every interface so an orchestrator can reach it; `127.0.0.1` keeps it local (tests use this, which also avoids a Windows firewall prompt per test binary). |
| `--cqrsLagThreshold` | `5s` | how old the oldest event a read model (a Go or JS projection) has not yet applied may be before `/readyz` counts it behind. |
| `--cqrsCatchUpDeadline` | `60s` | how long the initial catch-up may take before a master serves anyway. |
| `--cqrsOpsURL` / `CQRS_OPS_URL` | `http://<hostname>:<ops port>` (the `--cqrsOpsBind` address instead of the hostname when that names one) | the ops port's base URL as other nodes reach it. A master writes it into its heartbeat so a stale secondary can ask whether the master is up; set it wherever the hostname is not reachable (NAT, containers). Anything but an absolute http(s) URL stops the node from starting. |
| `--cqrsHeartbeatInterval` | `1s` | how often a master upserts its heartbeat row, and a secondary measures it. |
| `--cqrsStaleThreshold` | `5s` | how old a secondary's view of the heartbeat may be before `/readyz` reports `replication_stale`. |
| `--cqrsDependencyCheckInterval` | `5s` | how often the required dependencies are checked. |
| `--cqrsDependencyFailures` | `3` | consecutive failed checks before a required dependency counts as down. |
| `--cqrsTelemetryURL` / `CQRS_TELEMETRY_URL` | unset (no push) | the bus the node pushes a JSON snapshot of its `cqrs_` series to; the scheme selects the transport (`nats://host:4222`). Best-effort and never a dependency of `/healthz` or `/readyz`. An invalid URL, or a scheme with no transport in this binary, stops the node from starting; an unreachable bus does not. |
| `--cqrsTelemetryInterval` / `CQRS_TELEMETRY_INTERVAL` | `15` | seconds between snapshots, decimals allowed (a Go duration such as `15s` also works as a flag value). |
| `--cqrsDrainDeadline` | `5s` | how long a node may spend draining on shutdown (in-flight requests, then the consumers' event in hand, together) before the stores are closed under whatever is left. Keep it inside your supervisor's stop grace period (Docker's is 10s). |

- `GET /healthz` there answers `200` whenever the process can answer at all, with `status`,
  `contract_version`, `node_id`, `identity`, `instance`, `host`, `stack`, `role` and `started_at`.
  The identity fields are `null` while the node boots, then match "Node identity" above.
- `GET /readyz` there says whether to route traffic to this node: `200` for `ready` or
  `degraded`, `503` for `not_ready`, with `status`, `role`, `node_id`, `contract_version`,
  `reasons` and `checks` (`write_lag_seconds`, `projection_lag_seconds`, `dependencies`). It is
  `not_ready` with reason `starting` while booting, then `catching_up` once the traffic port
  listens, until every projection is within `--cqrsLagThreshold`; then `ready`, with `reasons`
  empty. A projection that later falls behind or blocks reports `projection_behind` /
  `projection_blocked`: `degraded` on the master (so the only writer never leaves the pool),
  `not_ready` on a secondary. For the same reason a master still catching up after
  `--cqrsCatchUpDeadline` serves anyway; a secondary keeps catching up. Reactors and effect
  functions never affect readiness.
- **Telemetry push.** With `--cqrsTelemetryURL` set, the node publishes each snapshot as JSON (the same
  figures `/metrics` returns) to the subject `cqrs.telemetry.metrics.<node_id>`: once it has an identity, then
  every `--cqrsTelemetryInterval`, and once more as draining begins so a monitor sees `draining`, not silence.
  A snapshot the bus cannot take within a second is dropped, never queued, and the log says so once per outage.
  The transport sits behind an interface (package `telemetry`); the NATS client is its own package
  (`telemetry/natstransport`).
- **Draining.** On `SIGTERM`/Ctrl+C `/readyz` goes `503` `draining` first, so whatever routes to
  this node stops; the HTTP server then finishes its in-flight requests; then each consumer finishes
  the event it is applying, checkpoints it and stops (the next start resumes from the next event; it
  does not catch up first). The ops port answers until the process exits. `--cqrsDrainDeadline`
  bounds all of it: past it the node closes its stores anyway, logs that it did, and an interrupted
  event is redone on restart.
- **Replication freshness.** A master upserts one heartbeat row (`writer_heartbeat`, beside the
  event log in `events.db`, never an event) every `--cqrsHeartbeatInterval`. A secondary reports
  that row's age as `write_lag_seconds`. Older than `--cqrsStaleThreshold`, it asks the master's
  `/healthz`: master up means this secondary's replication is behind (`not_ready`,
  `replication_stale`); master unreachable means a shared outage, so it keeps serving visibly stale
  reads (`degraded`, `replication_stale`). A secondary that has never seen a heartbeat is
  `not_ready`, `replication_unknown`.
- **Required dependencies** are listed under `checks.dependencies`: `event_store` on every node,
  and `writer` (the master, found through its heartbeat) on a secondary. The event store down is
  `event_store_unavailable` (`degraded` on the master, `not_ready` on a secondary); the master down
  is `dependency_unavailable`, `degraded`. Maintenance mode reports `degraded`, `maintenance`; JS
  deciders or reactors skipped at boot (without `--cqrsStrictBoot`) report `degraded`,
  `functions_skipped`.
- `GET /metrics` there serves the contract's `cqrs_` series in the Prometheus text format, every
  one present from the first scrape: identity, readiness, commands by outcome (`accepted`,
  `rejected`, `conflict`, `unavailable`, `error`) with a duration histogram, events appended,
  each consumer's lag and state, and the dead-letter depth. A secondary counts no commands (it
  forwards them) and appends no events.
- It is **not** the traffic port (`--http`), and never belongs behind an ingress: it is
  unauthenticated, so the network path is the security boundary.
- Several nodes on one machine must each set their own ops port; only one can bind the default.
- `serve` must be the first argument (`pocketcqrs serve --http ...`), as everywhere in these docs:
  that is how the binary knows to bind the ops port before PocketBase bootstraps.

## Multi-node (single writer, multiple readers)

One master appends to `events.db`; any number of secondaries poll a
replicated copy of that file read-only and run their own local projections.
Only the master runs the side-effecting tiers — effect functions
(`//@trigger event`), reactors (Go and `//@trigger reactor`) and cron
(`//@trigger cron`); a secondary loads the same function files but never
registers those, at boot or on reload, so each effect fires once for the
fleet, not once per node.
There is no leader election — the master is fixed by configuration.
`data.db` (auth records, settings, signing secrets) is per-node and **never
replicated**; only `events.db` is.

**Verified today**: a secondary pointed at the master's `events.db` by a
plain shared local path (`--cqrsEventsPath`, same machine or a filesystem
both processes see directly) — this is what every test and this project's
own smoke suite uses. **Genuine cross-host replication uses LiteFS** (see
"Cross-host replication with LiteFS" below) — decided and tested at the
same-host, two-process level; not yet separately verified across a real
network, though the mechanism is architecturally the same either way. Do not
point `--cqrsEventsPath` at a network-mounted (NFS/SMB) copy of the file as a
substitute for either approach: `events.db` runs in WAL mode, and SQLite's
own documentation states WAL is not safe over network filesystems (the
`-shm` coordination file needs shared-memory semantics those don't reliably
provide) — a stated incompatibility, not a scale-dependent risk.

| flag | default | meaning |
| --- | --- | --- |
| `--cqrsRole` | `master` | `master` appends to `events.db`; `secondary` polls a replica read-only and refuses local writes |
| `--cqrsEventsPath` | `<dir>/events.db` | where `events.db` lives — a secondary points this at the master's replicated file (a LiteFS FUSE mount path, for genuine cross-host — see below) |
| `--cqrsRequireExistingEventLog` | `false` | master only: refuse to start if `events.db` (at `--cqrsEventsPath`) does not already exist, instead of creating an empty log. Turn it on for a master whose log lives on a LiteFS mount once the log exists; leave it off for the first boot that creates it. A secondary always requires an existing log |
| `--cqrsVFS` | *(none)* | **dead hook — not the cross-host mechanism.** A SQLite VFS name to open `events.db` through on a secondary, if one is already registered with the driver. Nothing in this codebase registers a VFS, and LiteFS (the actual decided mechanism) does not use this flag at all — it works by FUSE-mounting a directory, not by SQLite VFS registration. Leave this unset |
| `--cqrsMasterAddr` | *(none)* | the master's base URL; when set on a secondary, commands are proxied there instead of refused |
| `--cqrsLiteFSEvents` | *(none)* | on a secondary, LiteFS's event stream (e.g. `http://localhost:20202/events`): its engine runs as soon as LiteFS has applied a master transaction to the replica, rather than at its next 1 s tick (which stays as the guarantee). A dropped stream is subscribed to again after 1 s, doubling to 30 s while it keeps failing |
| `--cqrsForwardAuth` | `false` | also route PocketBase's own auth-collection traffic (login, token refresh, `_users`/`_superusers` records — reads included) to the master, since a secondary's copies of those tables are unrelated local tables, not replicas |
| `--cqrsVerifyAuth` | `false` | verify bearer tokens against the master with a bounded local verdict cache, so a secondary's own authenticated **local** reads work; implies `--cqrsForwardAuth` |
| `--cqrsVerifyCacheTTL` | `5m` | how long a verdict is trusted before re-checking, always additionally capped by the token's own `exp`. Also the revocation-lag bound |
| `--cqrsVerifyGrace` | `0` | opt-in: how far past expiry a stale verdict may still serve while the master is **unreachable** (never past the token's `exp`). `0` fails closed |
| `--cqrsOpsVerifyCacheTTL` | `30s` | a shorter, independently-tunable `--cqrsVerifyCacheTTL` for the read-only, capability-gated ops routes (`capability-verify-shape-decision.md`); shares `--cqrsVerifyGrace`'s outage policy |

A read-write-capable secondary is these three together:

```sh
pocketcqrs serve --cqrsRole secondary \
  --cqrsEventsPath /replica/events.db \
  --cqrsMasterAddr http://master:8090 \
  --cqrsVerifyAuth
```

`/replica/events.db` above is deliberately generic — same-host, it's a path both processes see
directly; under LiteFS, it's the `events.db` inside that node's own FUSE mount (see below).

### Cross-host replication with LiteFS

Decided after evaluating Litestream first: Litestream's `restore -f` follow mode stalls 30-90+
seconds under a continuously-polling reader (confirmed cross-platform, not a Windows quirk) —
exactly what a live secondary's own read loop is, so it cannot deliver the low-latency replication
this design needs. [LiteFS](https://github.com/superfly/litefs) was tested under the identical
scenario and showed no stall: writes replicate in roughly 1-2s, with no accumulating lag under
sustained load. **`static` lease, not `consul`** — this project's multi-node design has one fixed
master by configuration, deliberately no automatic failover (see "Manual promotion" below), so
`static` needs no extra infrastructure. `consul` lease remains a real option if automatic failover
is ever actually taken up as its own project — not something to reach for by default.

**CORRECTED 2026-11-17:** the Litestream stall above was pocketcqrs's own doing. A secondary kept an idle read-only
connection open on the followed copy; with Litestream 0.5.17 that copy is in WAL mode, where an open connection holds
a shared lock on the file for its whole life, and `restore -f` needs an exclusive lock to apply each transaction, so on
Linux it stalled for good. `events.OpenReadOnly` now keeps no idle connections, and a live secondary follows through
Litestream in about a second (`TestLitestreamFollowsUnderConcurrentReader`, skipped as a known issue until then, and
`TestLitestreamSurvivesRealProcessKills`). LiteFS stays the documented choice; the reason above no longer holds.
If you run Litestream anyway: a `restore -f` killed early often cannot resume ("cannot resume follow mode: saved TXID
... is ahead of latest snapshot"). Its supervisor must then delete the copy and its saved position (every file named
like the copy), restore again, and restart the secondary, which still has the deleted file open.

LiteFS is a FUSE filesystem: it intercepts writes to a mounted directory and replicates them to
other nodes, transparently to whatever opens files inside that directory. **The master's own
`events.db` has to be opened from inside the FUSE mount, not a plain path** — this is the one real
structural difference from a design like Litestream's, where a sidecar could tail an
already-running master's plain file. `events.Open`/`events.OpenReadOnly` need no code changes to
work through a FUSE mount — verified directly against both.

LiteFS is not a pocketcqrs dependency (`go.mod` stays clean) — it runs as its own binary, one per
node, alongside `pocketcqrs serve`. Get it from [GitHub
releases](https://github.com/superfly/litefs/releases) or build it from source
(`CGO_ENABLED=1 go build ./cmd/litefs` — needs `gcc`). Linux only: LiteFS is FUSE-based, and FUSE
has no Windows or (without extra setup) macOS story.

#### Config shape

One `litefs.yml` per node. The primary:

```yaml
fuse:
  dir: "/litefs/mnt"       # pocketcqrs's --cqrsEventsPath points inside here
data:
  dir: "/litefs/data"      # LiteFS's own internal storage -- not the FUSE mount
http:
  addr: ":20202"
lease:
  type: "static"
  hostname: "primary"
  advertise-url: "http://master.internal:20202"
  candidate: true
```

Every secondary uses the same shape with `candidate: false` and its own `fuse.dir`/`data.dir` — but
**`lease.advertise-url` is always the primary's address**, on every node including the primary
itself (the primary's own address just happens to equal its own `advertise-url`). This is not a
per-secondary setting to vary; it's the fixed address of whichever node is currently primary.

Run `litefs mount -config litefs.yml` as its own process on every node, then point pocketcqrs's
`--cqrsEventsPath` at `<fuse.dir>/events.db`:

```sh
# on the primary, after `litefs mount -config primary.yml` is running:
pocketcqrs serve --cqrsEventsPath /litefs/mnt/events.db ...

# on a secondary, after its own `litefs mount -config secondary.yml` is running:
pocketcqrs serve --cqrsRole secondary \
  --cqrsEventsPath /litefs/mnt/events.db \
  --cqrsMasterAddr http://master:8090 \
  --cqrsLiteFSEvents http://localhost:20202/events \
  --cqrsVerifyAuth
```

pocketcqrs must not start reading/writing `--cqrsEventsPath` before its node's `litefs mount` has
actually become primary or finished syncing — starting them as two separately-supervised processes
(the shape tested and documented here) needs that ordering handled by your process supervisor
(health-check gate, or a startup script polling for the primary's log line
`"primary lease acquired"` / the secondary's mount directory appearing). LiteFS also offers an
`exec:` config option that runs a given command as its own supervised subprocess only once the node
is ready, folding both processes into one unit — a real option, not yet exercised by this project's
own testing, which deliberately keeps `litefs mount` and `pocketcqrs serve` as two separate,
independently-inspectable processes.

**Restarting a killed `litefs mount`** (found by `TestLiteFSSurvivesRealProcessKills`, 2026-11-17): the node reading
through the mount still holds files on it, so a plain unmount fails and LiteFS then refuses to mount again ("mkdir
...: file exists"). The supervisor clears it with a lazy unmount, `fusermount3 -uz <dir>`, starts `litefs mount`, waits
for it as above, and restarts the node, whose open files belonged to the old mount. With that, a master, a primary
`litefs mount` or a secondary's, killed part way through a burst, loses no acknowledged command and the secondary ends
holding exactly what the master holds.

Backstop for the master: pass `--cqrsRequireExistingEventLog` once the log exists. Started before
the mount is up, a master otherwise creates a fresh, empty `events.db` on the bare mount point and
serves as if history were empty; with the flag it exits with `events: event log does not exist`
instead, and the supervisor's restart retries it. Leave the flag off only for the very first boot
that is meant to create the log.

#### Adopting LiteFS on an existing deployment

A single-instance deployment does not need to decide about LiteFS up front. Run on a plain
`--cqrsEventsPath` for as long as you want; when you're ready for a secondary, migrate the existing
`events.db` in with:

```sh
litefs import -url http://localhost:20202 -name events.db /path/to/existing/events.db
```

against an already-running (empty) primary. Verified directly: all pre-existing data survives, the
primary keeps appending normally afterward, and a secondary attached only after the import receives
the complete history automatically, indistinguishable from a database that lived inside LiteFS from
the start.

**Do not just `cp` the existing file into the FUSE mount** — this fails outright
(`Input/output error`), and if the failure isn't checked, pocketcqrs will silently open a fresh,
empty database at that path instead of the real one (unless `--cqrsRequireExistingEventLog` is set,
which refuses to start instead). `litefs import` is the only supported path.

#### Restarts

- **A secondary restarting** (same config, same local data dir) resyncs from its own persisted
  state in a fraction of a second — not a from-scratch replica rebuild. Safe to restart routinely
  (deploys, host reboots) without special handling.
- **The primary restarting** with the same config (`candidate: true` unchanged) resumes as primary
  cleanly — re-acquires its lease, all prior data intact, accepts writes immediately. Also no
  special handling needed for an ordinary process restart.

#### Manual promotion (the actual failover mechanism)

`static` lease has **no automated handoff** — a secondary cannot be promoted by any LiteFS command
or API call. If the primary is gone for good, promote a synced secondary manually:

1. Confirm which secondary is most caught up (least lag), if more than one exists.
2. Edit that secondary's `litefs.yml`: `lease.candidate: true`, `lease.advertise-url` set to **its
   own** address.
3. Restart its `litefs mount` process. It becomes primary, retaining everything already replicated
   to it, and immediately accepts writes.
4. Restart `pocketcqrs serve` on that node with `--cqrsRole master` (dropping `--cqrsRole secondary`
   and its forwarding flags).
5. Update every other node's `litefs.yml` (`lease.advertise-url`) to point at the new primary and
   restart them.

**Data-loss window, stated plainly rather than left implicit**: any write that had not yet
replicated to the promoted secondary at the moment the old primary failed is genuinely lost — this
is inherent to any primary/secondary replication design, not a LiteFS defect, but it is exactly what
an operator needs to understand before promoting during a real incident. If the old primary is still
reachable enough to check (a graceful failover, not a hard crash), confirming replication lag is
near zero before promoting avoids this entirely.

### How auth works across nodes

PocketBase verifies a token with per-record + per-collection key material
that lives only in each node's own `data.db` — so no node can verify a
token another node minted, and secrets are deliberately never synced (a
compromised secondary must gain nothing). Instead:

- **Login forwards.** With `--cqrsForwardAuth` (implied by
  `--cqrsVerifyAuth`), every auth flow is proxied to the master, so every
  token a client holds is master-minted.
- **Verification asks the master.** The master exposes
  `POST /api/cqrs/auth/verify` — a validity oracle running exactly the
  check it applies to its own requests, returning the record the token
  belongs to and nothing more. A secondary materializes a local auth
  context from the answer and caches the verdict for `--cqrsVerifyCacheTTL`
  (SHA-256 of the token as the key; the raw token is never stored).
- **Writes always end at the master** and are verified there per request —
  the cache is only ever about a secondary's own local reads.
- **Every mutating or superuser-only ops route never uses the cache** —
  `/deadletters/{id}/retry`, `/deadletters/retry`, `/deadletters/{id}/dismiss`,
  and `POST /admin/mode` re-verify against the master on every request, so
  revoking an operator's token (rotating its `tokenKey`, or — for a
  capability grant, see below — editing it away) bites immediately, not
  after a TTL window.
- **The five read-only, capability-gated ops routes DO use the cache** —
  `GET /events`, `GET /streams`, `GET /deadletters`, `GET /admin/mode`,
  `GET /catalog` — but with their own, shorter `--cqrsOpsVerifyCacheTTL`
  (default `30s`) rather than the general `--cqrsVerifyCacheTTL`, and the
  same opt-in `--cqrsVerifyGrace` outage tolerance
  (`capability-verify-shape-decision.md`, 2026-09-28): the whole point of
  these routes is staying usable when the master is having a bad day, so a
  per-request master round trip would defeat that. Serving on a stale,
  within-grace verdict logs a warning rather than doing so silently.
- **Master unreachable**: a live cached verdict keeps serving; anything
  else answers `503` (not `401` — a re-login cannot work either while the
  master is down), unless `--cqrsVerifyGrace` opts into serving expired
  verdicts for a bounded window. The tradeoff is explicit: grace extends
  availability through an outage and extends the revocation lag by the
  same amount.

Known limits on a secondary: API rules referencing hidden fields of the
authenticated record evaluate against the verdict's serialization, which
omits them; protected-file tokens are not covered; rate-limit state stays
per node.

### Capability-based access below superuser

Five read-only ops routes accept more than a superuser token:
`GET /api/cqrs/events`, `/streams`, `/deadletters`, `/admin/mode`, and
`/catalog`. Every other ops/admin route (dead-letter retry/dismiss, the
`POST /admin/mode` mode switch, function admin, dryrun, scaffold, reload)
stays superuser-only — this does not touch write access anywhere.

A superuser still passes every one of these unconditionally, exactly as
before. Additionally, ANY authenticated record — from any auth collection,
not only the `roles` one below — whose own `capabilities` JSON field
contains the route's capability string also passes:

| route | capability string |
| --- | --- |
| `GET /api/cqrs/events` | `ops.events.read` |
| `GET /api/cqrs/streams` | `ops.streams.read` |
| `GET /api/cqrs/deadletters` | `ops.deadletters.read` |
| `GET /api/cqrs/admin/mode` | `ops.mode.read` |
| `GET /api/cqrs/catalog` | `ops.catalog.read` |
| `GET /api/cqrs/catalog/live` | `ops.catalog.read` |

`pocketcqrs` provisions a `roles` auth collection for this (every login
method enabled — a role record is a real person signing in, unlike
`pocketcqrs-extensions`' `service_accounts`) with one `capabilities: json`
field: an array of capability strings. Every collection rule is nil
(superuser-only management, same sensitivity as editing superusers), so
create a role and grant it capabilities through PocketBase's own admin UI
(`/_/`) — there is no separate dashboard for this. `["ops.events.read",
"ops.streams.read", "ops.deadletters.read", "ops.mode.read",
"ops.catalog.read"]` reproduces the full "poweruser" observability tier the
decision doc originally asked for; a subset is just as valid (e.g.
`["ops.catalog.read"]` alone for a role that should only ever see the
platform catalog).

One capability string per route, deliberately, not one shared grant — a
future role can be scoped to a subset with no schema or gate change, the
actual point of building a general per-capability model (the accepted
`pocketcqrs-futures` decision) instead of a single fixed tier. The gate is
collection-agnostic (`authverify.RequireCapabilityCached`): it does not know
about the `roles` collection by name, only about a `capabilities` field on
whichever record authenticated — so a future role/permission field on a
different collection (e.g. an end-user `users` collection) composes with
zero gate changes.

Multi-node: these five routes use `RequireCapabilityCached` (`v == nil`
uses the request's already-loaded auth record; with a `--cqrsVerifyAuth`
`Verifier`, it verifies against `--cqrsOpsVerifyCacheTTL`'s cache — see
"How auth works across nodes" above). `RequireCapability` itself (fresh,
no cache) still exists for any future mutating or otherwise
revocation-sensitive capability-gated route. The `pocketcqrs-dashboard` UI
itself is not capability-aware yet — a role session can reach these five
routes directly, but the dashboard's own nav/panels are not filtered per
role (tracked as follow-up work, not part of this build).

### The `users` collection (end-user identity)

`pocketcqrs` also always provisions a plain, ordinary `users` auth
collection — deliberately unrelated to everything above. `roles` and
`_superusers` gate operator/ops-dashboard access; `service_accounts`
(`pocketcqrs-extensions`) is for non-human integration credentials. `users`
is neither: a blank slate for whatever end-user identity your own app
needs, with no `capabilities` field and no special access of any kind — a
`users` record can never satisfy `RequireCapability` or `RequireSuperuser`,
no matter what fields your app adds to it later.

Out of the box it ships with:

- Password auth on, everything else PocketBase's own defaults.
- `CreateRule ""` — open self-registration, the common baseline for a
  collection literally named `users`.
- `ListRule`/`ViewRule`/`UpdateRule`/`DeleteRule` `"@request.auth.id = id"`
  — a signed-in user sees and manages only their own record.

All four of those are ordinary collection settings, changeable at any time
through PocketBase's own admin UI (`/_/`) or your own migration — lock down
self-registration, add OAuth2 providers, whatever your app needs. **Used at
the app level, by design**: core's own migration
(`users.RegisterCollection`) is create-only — it never touches an
already-existing `users` collection — so your app's own migration can
safely fetch it (`app.FindCollectionByNameOrId("users")`) and add fields on
top, the same additive pattern `//@schema` reconcile already uses, without
fighting a later pocketcqrs boot reasserting a narrower shape.

**One thing core does reassert on every boot:** the `CreateRule` and
`UpdateRule` refuse a request that sets the role field (`--cqrsRoleField`) or
the subject field (`--cqrsSubjectField`) — `@request.body.role:isset = false`
is ANDed onto whatever rule your app set (a superuser-only rule stays as it
is). Read models' access rules read those fields from the caller's auth
record, so without this a user could register as, or promote themselves to,
any role. Set them as a superuser or from a command handled server-side.

#### Signed in elsewhere, passed on by a frontend

For a frontend that is a program of its own, and signs people in at an OpenID
Connect server (Authentik, Keycloak and the like). It sends the server's access
token as the bearer token of each request it makes for them, and several
programs can take the same sign-in:

```sh
pocketcqrs serve \
  --cqrsSignInIssuer=https://signin.example/application/o/the-app/ \
  --cqrsSignInAudience=the-app \
  --cqrsSignInRole=member
```

- **What is checked:** the signature, with the keys the issuer publishes
  (public-key methods only); the issuer; that the token is for a named audience;
  that it has not run out, by more than 30 seconds for two machines' clocks. The
  server must issue its access tokens as signed JWTs (in Authentik: give the
  provider a signing key). A token under which somebody acts for another person
  (`act`) is refused, and so is a sign-out notice. An id token of the same issuer
  and audience is taken as an access token is. How long a token lasts is the
  server's to say: keep it to minutes. Signing out ends nothing here before that.
- **One issuer, so one application for all your frontends,** where each
  application has an issuer of its own, as Authentik's have by default. Several
  audiences help only where applications share an issuer. The issuer's
  description must be under its own address
  (`<issuer>/.well-known/openid-configuration`): Authentik's other issuer mode,
  "same identifier for all providers", does not work here yet.
- **Who the caller is:** with `--cqrsSubjectField=subject` (any field name), the
  token's subject as the server gives it. It is what every other program that
  signs people in at the same server knows them by, so what one program says
  about a person means the same person in the next. Such a subject has to be 1 to
  128 letters, digits, dots, dashes and underscores; a token with another is
  refused. Some servers put other characters in some people's (Auth0's `|`,
  Keycloak's `:` for people from another directory), so look at yours first. Without the flag it is `signin-` and 32 hexadecimal digits, made from
  the issuer and the subject (`signin.CallerID`), which no other program knows.
  Either way it is the event's `actor`, and what an owner is compared with, so it
  is in your events for good. **A server that names its people afresh makes
  everyone somebody else,** and so, without the flag, does a new issuer address or
  a renamed or second application. Nothing links the two: settle this before real
  people sign in.
- **What they may do:** what the one role you name opens, and what is open to any
  signed-in caller, a command with no rule among it. No role, group, name or
  address in the token is read.
- **What is kept:** a row in the auth collection `outside_users`, the id, the
  subject where the field is named, and the role, because access rules (`@request.auth.role`) look the caller up. The program
  shuts that collection at every start, so nobody can register or sign in there,
  and it does not start on one of that name made for something else. PocketBase's
  own routes for an account (changing its address, renewing its token, a token for
  protected files) answer these callers `403`.
- **When a sign-in ends,** so does a view followed with it, and the frontend opens
  it again with the next token. PocketBase's own realtime (`/api/realtime`) does
  not do that.
- **The server being down** does not stop this program starting. Its keys are read
  again an hour after they were last read, when a call comes, and are used for up
  to a day when they cannot be. Nobody whose key is known waits for that. With no
  keys, any request carrying such a token is answered `503`, one for a public page
  too; this program's own accounts go on working.
- **Several nodes:** give each the same flags, `--cqrsSubjectField` too. Each checks for itself. With
  `--cqrsVerifyAuth`, a token refused here is still shown to the master, so it is a
  `503` rather than a `401` while the master is down.
- **A refusal's reason** is in the log at debug level; the caller is told only
  `401`.

The model says none of this, and nothing generated changes with it.

#### Microsoft/Entra sign-in

Built: `GET /auth/microsoft/login` and `GET /auth/microsoft/callback`, plus
a session-cookie bridge so a signed-in visitor's cookie authenticates
subsequent requests (`pc_users_session`, `HttpOnly`, `SameSite=Lax`, same
shape as `pocketcqrs-dashboard/server.go`'s own cookie).

Configure it the ordinary PocketBase way — through `/_/` or your own
migration, on the `users` collection's OAuth2 settings, provider name
`"microsoft"` — then send visitors to `/auth/microsoft/login`. Nothing
here is Microsoft-specific beyond the provider name: PocketBase's own
built-in Microsoft/Entra provider (`tools/auth/microsoft.go`) does the rest
(PKCE on by default, tenant-pinned `authURL`/`tokenURL`, the
`idTokenEmailClaim` extra if you need it).

**The callback does not reimplement the OAuth2 exchange.** It calls
PocketBase's own real `/api/collections/users/auth-with-oauth2` handler —
over HTTP, at `--cqrsSelfAddr` — rather than driving `tools/auth` and
`app.Save` directly. That's deliberate: `auth-with-oauth2` is already on
["How auth works across nodes"](#how-auth-works-across-nodes)'s forwarding
suffix list, so on a `--cqrsRole=secondary` running `--cqrsForwardAuth`,
the exchange is transparently proxied to the master and the record lands
in the master's `data.db` — the same split-brain protection every other
native auth flow already gets, for free. A reimplementation would bypass
that middleware entirely (it intercepts by URL path, not by which code
happens to call it) and write to whichever node's local, un-replicated
`data.db` this handler's process happens to be — silently wrong on a
secondary. Set `--cqrsSelfAddr` to match `--http` if you change the
latter from its default.

The OAuth2 `redirect_uri` sent to Microsoft is derived from the incoming
request (`Host`, or `X-Forwarded-Host`/`X-Forwarded-Proto` behind a
reverse proxy) — that's fine because Microsoft's own app-registration
allowlist is the actual control on it. `--cqrsSelfAddr` is intentionally
a *different* value used for a *different* job (the internal exchange
call): deriving that one from request headers too would make it an SSRF
primitive, since nothing external validates where it points.

Not built: a login landing page (send visitors straight to
`/auth/microsoft/login`, or build your own link) and a logout route
(clearing `pc_users_session` is two lines your app can do itself). Neither
was in this feature's scoped shape.

## projection

```sh
pocketcqrs projection rebuild <name>
```

**Records a request; the server does the rebuild.** The command writes "rebuild
`<name>`" into this node's `data.db` and exits. The running server's engine
carries it out between its passes: it wipes the projection's collections,
resets its checkpoint to 0 and replays the event log through the current code
in its normal passes. If no server is running, it happens when one starts. The
same request can be made with `POST /api/cqrs/admin/projections/{name}/rebuild`
(superuser, answers `202`). Works for JS projections and, under `--tutorial`,
the example Go projections (`tasks`, `orders`), and on a secondary too (its
checkpoints and `data.db` are its own). Requesting it again before it runs is
the same request. Only a projection can be rebuilt, never a reactor or an
effect function.

The engine is the only thing that ever runs a projection. A rebuild with its
own engine beside the server's, as this command used to run, could apply the
same events twice, and two checkpoints overwrote each other.

**While it replays, the read model is empty or partial.** That is fine for
views (eventual consistency), and a live view shows it filling. It is not fine
for a **write-path read** of that projection. Today those are the command
authorization declarations that read a read model:
- `requiredOwnership.via`: refused (`403`) while the owning row is missing;
- `scope` (`resolveVia`, `memberOfVia`): refused while either row is missing.

They fail closed, so a rebuild refuses commands it would otherwise allow until
the replay passes those rows. Declare ownership with schema 3.15's
`requiredOwnership.stateField` instead (decided from the aggregate's own
stream, never a read model) and the first case goes away; `scope` remains a
read of another aggregate's read model.

## deadletter

Failed **effect-function** deliveries are captured with the full event
envelope, error, attempt count and timestamps (the checkpoint still
advances — poison never blocks the log). So are **reactions** (Go and JS
reactors, v0.41.0) that kept failing for any reason but their target's
refusal: the engine retries one with growing gaps for
`--cqrsReactionRetryFor` (an hour by default) before keeping it, and keeps a
reaction for an erased data subject at once. One still being retried is not
listed here: nobody has to act on it yet. A reaction's letter is replayed
through the reactor running in the server, so retry it from the dashboard or
the admin API; this command, running outside the server, leaves it as it was
(its cause and attempts kept) and says no consumer of that name runs here.

```sh
pocketcqrs deadletter list [--all]   # pending (+ resolved with --all)
pocketcqrs deadletter retry <id|all> # re-deliver through the CURRENT code
pocketcqrs deadletter dismiss <id>   # mark resolved without retrying
```

Retry semantics: a successful retry resolves the letter; a failing one
increments the attempt count and records the error. Replay the oldest
first: a reaction may depend on an earlier one. Projections do not
dead-letter — they block at the failing event by design.

A reaction's letter holds the streams its reactions had not yet reached
(`list` shows them as `holds:`). A later reaction to one of those streams
is kept behind it, naming it, and its replay is refused until the one ahead
is resolved or dismissed; `retry all` replays by event position.

The same three actions are on the HTTP API
([`POST /api/cqrs/deadletters/{id}/retry|dismiss`](gateway.md#operations)) and
on the ops dashboard's Consumers page. All of them share one implementation,
so they adjudicate a retry identically — the CLI is for an operator at a
shell, the API for one at a browser.

## dryrun

Runs candidate JS code against real history without appending events or
touching collections. The general workflow: extract fixtures, change code,
dry-run, deploy.

```sh
pocketcqrs dryrun extract <aggregate> <id> [--file out.json]
pocketcqrs dryrun decider <file.js> [aggregate-id]
pocketcqrs dryrun decide <file.js> <aggregate-id> <command> [payload-json]
pocketcqrs dryrun projection <file.js> [--diff]
```

- **extract** — dump a stream as a JSON fixture (the harness's "prior
  events").
- **decider** — fold existing streams of the decider's aggregate through the
  candidate code; prints stream/event counts, and the final state for a
  single id. Evolve errors and undeclared `//@handles` coverage fail the run.
- **decide** — fold one stream, then show the events a command WOULD
  produce (nothing is appended). **A domain rejection is a verdict, not a
  command failure**: the CLI exits `0` and prints "The decider REFUSED this
  command... This is a domain answer, not a failure." — the same
  `{ok:false, rejected:true}` shape the HTTP dry-run returns as a `200`.
- **projection** — simulate over the whole log in memory (upsert/delete
  counts, final rows per collection). `--diff` compares the simulation
  against each live collection and prints per-collection differences.
  A projection's `pb` reads (its own collections only) are served from
  the rows simulated so far, so a read-modify-write projection diffs
  cleanly too.

The same checks run over HTTP at
[`POST /api/cqrs/admin/dryrun`](gateway.md#dry-run) (source in the body
rather than a path, so the ops dashboard's editor can dry-run code that has
never been written to disk), and from the dashboard's Functions page. One
difference worth knowing: the HTTP `decider` mode also applies the gate a
reload applies — the contract probe and `//@handles` coverage — so it answers
"would a reload accept this?", which folding alone cannot for an aggregate
with no history yet.

## system

```sh
pocketcqrs system maintenance status   # print the current mode
pocketcqrs system maintenance on       # reject domain commands (503)
pocketcqrs system maintenance off      # resume serving
```

The mode is persisted in `events.db` and read per request, so these commands
work from a separate process while `serve` is running and take effect
immediately. Maintenance is the barrier for reloading schema-bearing
function files — see the [reload endpoint](gateway.md#admin).

## catalog

```sh
pocketcqrs catalog                     # Markdown + Mermaid to stdout
pocketcqrs catalog --json              # the raw catalog document
pocketcqrs catalog --skeletons docs/domains [--force]
```

Introspects the platform: registered aggregates (Go and JS, with declared
handles/transforms), empirical event types and version ranges from the log,
consumers (kind, triggers, owned collections, checkpoints), guarded
collections, HTTP/cron functions, and reactor flows derived from causation
metadata. The Markdown rendering includes a Mermaid flowchart
(aggregates → consumers → collections, plus empirical reactor edges).

`--skeletons` writes one domain-doc skeleton per aggregate (the
[convention template](../domains/README.md)) — events, flows and
implementation prefilled, commands left as TODO rows. Existing files are
skipped unless `--force`.

## pack

```sh
pocketcqrs pack export <outdir> --name <name> [--version v] [--description d]
    [--functions a.js,b.js] [--collections c1,c2] [--aggregates agg1,agg2]
pocketcqrs pack import <packdir> [--force]
```

Export bundles function files (default: all `.js` in `--functionsDir`) plus
optionally plain (non-projection-owned) collection schemas into a domain
pack directory (`manifest.json`, `pb_functions/`, `collections.json`).
Projection-owned collections are refused on export — they're recreated from
`//@schema` on import. Both directions load-validate the function files
first. `--aggregates` records which aggregate names the pack claims — the
selection boundary `events export` (below) uses; it has no effect on the
code/collections export itself.

Import copies the function files into `--functionsDir` (skipping existing
unless `--force`) and applies `collections.json` via PocketBase's native
collection import. Activate with a restart or a maintenance-mode reload.
See [domain packs](../packs.md).

## events

```sh
pocketcqrs events export <packdir>
pocketcqrs events import <packdir> [--dry-run]
```

Moves a pack's **committed event history** — a separate, opt-in layer from
`pack export`/`pack import`'s code, for slice/merge only, never the
ordinary dev→production promotion workflow. `export` reads the pack's
`manifest.json` (`--aggregates` from `pack export`, above) and writes
`events.ndjson` into the same directory. `import` bulk-inserts it, refusing
on any exact stream collision or on the target already having any stream
under a colliding aggregate *name*, and fast-forwards every currently
registered effect-tier consumer's checkpoint (reactors, event-triggered
effect functions — never projections) past the imported batch, so nothing
with a real side effect re-fires against history that already happened at
the source. Refuses before reading `events.ndjson` at all if the pack's own
code isn't already imported and active — import and activate the pack's
code first. `--dry-run` previews the collision outcome and the would-be
checkpoint advances without writing anything. See [domain
packs](../packs.md#event-data-slicemerge).

## skill

Agent skills for [Claude Code](https://claude.com/claude-code), carried inside the binary.

```sh
pocketcqrs skill list                       # what this binary carries
pocketcqrs skill install                    # into ~/.claude/skills (every project)
pocketcqrs skill install --dir .claude/skills   # into this project only
pocketcqrs skill install --force            # overwrite files you have edited
```

The skills are also in the repo at `.claude/skills/`, which Claude Code finds on its own
if you cloned it. Install them when you did **not** clone — when you ran `go install` and
write your functions in a directory of your own, which is the ordinary way to use
PocketCQRS and the case the in-repo copy cannot reach.

Existing files are left alone unless `--force`, so an edited skill is never overwritten
silently. This is the one command that does **not** bootstrap the app: it copies files and
touches nothing else, so it will not create a `pb_data/` in the directory you happen to be
standing in.

## superuser (PocketBase)

```sh
pocketcqrs superuser upsert <email> <password>
```

Create/update a superuser (admin UI + reload endpoint auth).

## init

```sh
pocketcqrs init go <module> --model <document.json> [--dir dir]
    [--version vX.Y.Z] [--pocketcqrs checkout]
```

Starts a program of your own, in its own repository, with a document's Go
domains compiled in: `go.mod` (pocketcqrs required and as a tool), `main.go`,
`generate.go`, the document under `model/`, a `Dockerfile`, and the code
generated under `domain/`. It writes nothing into pocketcqrs, refuses a
directory that is not empty, and keeps nothing when the document cannot be
generated. `--dir` defaults to the module path's last element; `--version`
to the version this binary was built from. `--pocketcqrs` builds against a
checkout through a `replace`, for trying an unreleased version only. Like
`schema import` it runs without bootstrapping PocketBase. See
[the Go guide](../go-guide.md#your-own-program).

## schema

```sh
pocketcqrs schema import <document.json|manifest-dir> [--out dir] [--docs dir]
    [--aggregate <elementId>=<name>]... [--lang js|go] [--force]
pocketcqrs schema verify <document.json|manifest-dir> [--functions dir]
    [--slice id] [--scenario id]
    [--lang js|go] [--pocketcqrs dir] [--aggregate <elementId>=<name>]...
pocketcqrs schema link send <sender.json> --architecture <links.json> --out <messages.json>
pocketcqrs schema link receive <receiver.json> --architecture <links.json> --in <messages.json>
    [--edge id]... [--system id]... [--functions dir] [--lang js|go] [--pocketcqrs dir]
pocketcqrs schema openapi <document.json|manifest-dir> [--out file] [--lang js|go]
    [--aggregate <elementId>=<name>]...
pocketcqrs schema export <document.json>
```

`openapi` describes the generated program's commands and reads as an OpenAPI
("Swagger") document, to standard output or `--out`, which it replaces: see
[the guide](../schema.md#describe-its-api-openapi-swagger).

`link` tests the links between two systems in code only: see
[the guide](../schema.md#test-a-link-between-two-systems).

`verify` runs the document's scenarios and writes nothing; it exits non-zero
when one fails (HAND doesn't count). `--slice` and `--scenario` run only the
slice or scenario they name (its id or exact name); naming nothing the
document has is an error. `--lang go` runs them against Go code,
compiled with a harness in a scratch module (`--pocketcqrs` names the
checkout it builds against when the binary isn't a released version).
`--functions` runs them against a host's own functions directory (with
`--lang go`, its Go packages) instead of the generated code: see
[the guide](../schema.md#verify-on-its-own-and-against-a-host).

Import and export [EventModeling](https://eventmodeling.org) documents —
see [the guide](../schema.md) for the mapping and what survives a round trip.

`import` accepts a single document or a split manifest directory. Without
`--out` it maps and reports without writing anything, which is the quickest
way to see what a document would produce. `--docs` writes per-aggregate
domain docs carrying the methodology prose (`reason`, `question`,
descriptions, hotspots) that has no home in code — ignored with `--lang go`.
Existing files are skipped unless `--force`, matching `catalog --skeletons`,
so a re-import cannot overwrite prose someone has edited.

`--aggregate` supplies the aggregate for an element the document leaves
untagged. Import **refuses** rather than guessing: the write side is
organised by aggregate, and deriving one from the swimlane would silently
merge unrelated stream families.

`--lang` picks the output language: `js` (the default, unchanged) or `go` —
a compiled decider/projection/reactor per [the Go guide](../go-guide.md)'s
JS→Go table. Inside a Go module (a `go.mod` in `--out` or above it) it also
writes `register.go` and the document it embeds: the wiring for a program
of your own, always rewritten (see `init` below). Outside one it prints
suggested registration lines instead. **Scaffolding, not migration**: there is no JS→Go transpiler,
`go` output is exactly as much a starting point as `js` output is — see the
Go guide for what "converting a domain" actually means per tier. Passing
`--docs` alongside `--lang go` prints a warning that it was ignored, rather
than writing nothing silently. Scenario checks (unless `--skip-scenarios`)
always run against the JS mapping of the model, and the completion text says
so for `--lang go`; `schema verify --lang go` runs them against the Go code
itself.

Nothing imported is live. Save the generated files through the editor or copy
them into `--functionsDir`, then reload — schema-bearing files behind the
maintenance barrier.

`export` reconstructs a document from the running catalog, synthesizing the
required-but-absent design-time pieces (one swimlane, a screen per
screen-bearing slice, `status: informational`) and reporting everything it
invented or could not carry.
