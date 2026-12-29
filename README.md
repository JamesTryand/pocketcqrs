# PocketCQRS

A CQRS + functions-as-a-service backend built on [PocketBase](https://pocketbase.io) as a Go dependency.

- **Write side**: commands arrive at a gateway route, are handled by Go [Deciders](https://thinkbeforecoding.com/post/2021/12/17/functional-event-sourcing-decider) (`InitialState` / `Decide` / `Evolve`), and commit as events to an append-only log — the source of truth.
- **Event store**: separate SQLite file `events.db` alongside PocketBase's `data.db`, with per-aggregate optimistic concurrency and a global position for catch-up.
- **Read side**: projections fold events into ordinary PocketBase collections, so the stock REST API, realtime subscriptions, auth rules and admin UI serve queries unchanged. Rebuild a projection offline with `pocketcqrs projection rebuild <name>`.
- **Write-guard**: direct record writes to guarded collections are rejected for everyone (superusers included); the only writer is the projection engine.
- **Sagas**: reactors are durable consumers that map committed events to follow-up commands, dispatched back through the registry with causation/correlation metadata — reactions become events like everything else.
- **Functions (FaaS)**: user-defined JS functions from `pb_functions/` — effects (`//@trigger event`), HTTP (`//@trigger http`), cron (`//@trigger cron`), projections (`//@trigger projection` + `//@schema`), full deciders (`//@trigger decider`), and reactors (`//@trigger reactor` + `//@dispatches`) mapping events to follow-up commands — with durability, determinism tiers and read-only query-side bindings per role. Commands and HTTP functions require PocketBase auth by default (`--cqrsAllowAnonymous` for dev).
- **Calling out**: a hard-bounded `$http` for event/cron functions and reactors, off unless `--cqrsAllowOutboundHTTP`, restricted to a deployment-wide host allow-list, with the resolved IP re-checked at dial time, no redirects, no retry, a concurrency cap and a body cap. Deciders and projections can never reach the network.
- **Multi-node**: single writer, multiple readers. A `--cqrsRole=secondary` node polls a replicated `events.db` read-only, runs its own projections, forwards commands and auth traffic to the master (`--cqrsMasterAddr`), and — with `--cqrsVerifyAuth` — verifies bearer tokens against the master with a bounded local cache, so authenticated reads work on a secondary without any secret ever leaving the master. See the [CLI reference](docs/reference/cli.md#multi-node-single-writer-multiple-readers).

## extcaller — the external-service-caller

`extcaller` (package `extcaller` + `cmd/extcaller`) is an optional, separately-run component: a
`consumers.Consumer` that matches committed events against configured `Rule`s, calls a third party
(a web request) through a bounded `outbound.Client` (the same allow-list/timeout/concurrency-cap guardrails as this
repo's own `$http`), and maps the response to follow-up commands dispatched back through the
gateway — never appends a raw event, so the decider keeps authority to accept or reject the result.
It runs as its own process, reading `events.db` **read-only**; it never opens it for writing and
never hosts a `decider.Registry`, so it can never become a second writer.

**This is a deliberate exception to "core stays small and reviewable."** Everything else
non-core — message-bus adapters, out-of-process read-model adapters, alternate transports, GitOps
deploy tooling — lives in the separate, private `pocketcqrs-extensions` repo, kept out of here for
exactly that reason. `extcaller` is the one exception because it's general-purpose enough to be
expected by any consumer of this project, not specific to one deployment's opinionated choices —
the same reasoning that already put the bounded outbound-HTTP primitive above (`$http` /
`outbound.Client`) in core rather than in extensions; `extcaller` is the layer built directly on top
of it. Like every non-core component, it is never reachable from a `Decide`/`Evolve` call — it's a
plain `consumers.Consumer`, same tier as a reactor, just out-of-process.

```sh
go run ./cmd/extcaller \
  -sourceEventsDB /path/to/target/pb_data/events.db \
  -localStore ./extcaller-local.db \
  -gatewayURL http://localhost:8090 \
  -allowedHosts api.example.com
```

**Run exactly one `extcaller` per deployment, against the master's `events.db`.** It writes no
projection, so it may run beside the server as its own process, but each request must be handled by
exactly one caller so it has only one result. Every replica holds the same log, so one per node would
make every call once per node. It skips events brought in by `events import` (they already happened
elsewhere; see `consumers.Effect`).

**The calls run off the engine's pass, from an outbox.** For a matching event the consumer only
records the work in its outbox (`-outbox`, its own SQLite file, beside `-localStore` by default), so
its checkpoint moves on at once. Its outbox worker does the work when it is due: the call, then the
follow-up dispatches, with the follow-ups kept in the entry so a retry never calls out twice. A failed
call, or a follow-up the gateway answers with a conflict (re-decided on the next try), maintenance or
a timeout, is due again `-retryBackoff` later: a due time, never a pause. `-retryAttempts` tries,
then a dead letter; a domain rejection dead-letters at once.

**A new rule starts at the log's end.** The first time a rule is seen it starts after the events already in the log
(for a caller that has never run) or at the caller's checkpoint (for one that has), recorded once in the outbox file,
so adding a caller never replays history into outside calls. A rule that means to act on history says `Backfill`,
on a caller of its own that has never run. `Config.Engine` (required) is the engine the caller is registered with;
where the log ends and where the caller is are read from it, so no other store can be passed by mistake.
`cmd/extcaller` builds its engine first and passes it. Once a call is answered, the entry is saved as called before any follow-up goes.

**The owner hears when a call will not be made.** A rule's `GiveUp` turns the attempts spent, a host not allowed or a
request that cannot be built into commands for the rule's owner (`GiveUpReason.Unknown` says whether the call may have
been done), so its decider records the outcome instead of waiting on a dead letter, which is still written for the
operator. A `HandleResponse` returning `extcaller.RetryableError` (for a 5xx, say) has the call made again after the
backoff.

**A call that is not one web request, inside your own program.** A rule may set `Call` instead of `BuildRequest` and
`HandleResponse`: a Go function from the event to its follow-up commands, for a program to run or a protocol other than
HTTP. An embedder wires it in one line, from `host.Options.Serve`:

```go
h.CallOut("newest-version", extcaller.RetryPolicy{MaxAttempts: 3, Backoff: 20 * time.Second}, extcaller.Rule{
	EventType: "VersionAsked", Backfill: true, Call: findIt, GiveUp: sayItWasNotFound})
```

Every error from `Call` is tried again except one marked with `extcaller.Permanent`; a call cut off by the program
stopping is not a try; and with a `GiveUp` the owner is told and no dead letter is written. The answers go straight to
the program's own deciders (`extcaller.InProcess`): an answer its owner refuses is logged and done, and one that cannot be
taken now is sent until it is. `Call` sets its own time limit, and nothing here checks where it goes: the host
allow-list is the web form's alone.

`EXTCALLER_GATEWAY_TOKEN` must be set (an environment variable, never a flag). `extcaller.Config.Gateway`
is a small interface (just the `Dispatch` method), not the concrete HTTP client under
`internal/gatewayclient` — that package is unreachable from outside this module by Go's own
internal-package rule. Use `extcaller.NewGatewayClient(baseURL, token, timeout)` for a working
`extcaller.Gateway`, or supply your own implementation. `cmd/extcaller/main.go`'s `rules()` function
is the extension point — it returns `nil` by default; a real deployment adds its own
`[]extcaller.Rule` there, or copies the file as a starting point for its own binary.

Pair it with `gateway.Config.ExternalCallerCollection` (`--cqrsExternalCallerCollection`) and a
service-account record (see `pocketcqrs-extensions`' `service_accounts`/`cmd/serviceaccount`) so its
dispatches get a recognizable `"extcall:<name>"` actor stamp and carry `Causation-Id`/`Correlation-Id`
headers, instead of a raw, unlabeled record id. Such a caller's commands are also not checked for
[what a request must carry](docs/reference/directives.md#request-command-json): they tell of what has happened.

## Status

**`v0.51.0`.** Usable and dogfooded; the API is not frozen. Not affiliated with PocketBase; upstream (`pocketbase/pocketbase`) is an unmodified dependency pinned in `go.mod`.

**It ships empty on purpose.** No aggregates, no collections, nothing you did not write — `--tutorial` opts into the example domains this repo uses to teach and to test itself.

## Using this with Claude Code

An agent skill ships with the project — the tiers, the reload loop, and the mistakes that
have each cost real time here. Cloned the repo? Claude Code finds `.claude/skills/`
by itself. Installed the binary instead?

```sh
pocketcqrs skill install
```

## Docs

- [Concepts](docs/concepts.md) — coming from CRUD: commands vs events, deciders, projections, write-guard, reactors
- [Getting started](docs/getting-started.md) — run it, first command, first function, hot reload
- [Tutorial](docs/tutorial.md) — a design document to a running slice, with real output including a real collision and how it's handled
- [JS guide](docs/js-guide.md) — directives, tiers, bindings, determinism, dry-run/dead-letter workflows
- [Go guide](docs/go-guide.md) — deciders, projections, reactors in Go
- [Ops dashboard](docs/dashboard.md) — browse the log, operate the barrier, retry dead letters, edit functions
- [Consuming](docs/consuming.md) — deployment patterns for frontends, ops tooling and external read-model sinks (with Caddyfiles)
- Reference: [directives](docs/reference/directives.md) · [CLI](docs/reference/cli.md) · [gateway](docs/reference/gateway.md)
- [Domain docs](docs/domains/README.md) — convention + dogfooded [task](docs/domains/task.md), [order](docs/domains/order.md), [note](docs/domains/note.md) (all three need `--tutorial`)
- [Domain packs](docs/packs.md) — export/import domains, versioning contract, trust model
- [EventModeling import/export](docs/schema.md) — map an eventmodelschema document onto a slice, and back; what round-trips and what does not
- [Contributing](docs/contributing.md)
- [Changelog](CHANGELOG.md)

## Development

Requires Go 1.25+.

```sh
go run . serve              # empty: no aggregates, no collections but your own
go run . serve --tutorial   # + this repo's example task/order domains
```

**PocketCQRS ships empty**, which is what you want for real work — a
framework should not create collections you did not ask for. `--tutorial`
opts into the example domains the docs walk through; their JS half lives in
[`examples/pb_functions/`](examples/pb_functions/README.md) and is copied in
rather than loaded from there.

Then open the PocketBase admin UI at `http://127.0.0.1:8090/_/`.

## Install

Two binaries, two install paths (`go install <module>@latest` covers only the
root main package):

```sh
go install github.com/jamestryand/pocketcqrs@latest                    # the backend
go install github.com/jamestryand/pocketcqrs/pocketcqrs-dashboard@latest  # the ops dashboard
```

`@latest` resolves to the newest semver tag (see the repo's tags; pin an
exact version with `@vX.Y.Z` or a commit hash). The dashboard prints its
version with `pocketcqrs-dashboard --version`.

## License

MIT (see `LICENSE`). PocketBase itself is MIT-licensed, (c) Gani Georgiev.
