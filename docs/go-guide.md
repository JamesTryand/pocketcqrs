# Go guide

The platform itself is Go: the event store, the decider registry, the
consumers engine, the gateway. Write your domains in Go when you want
compile-time safety; use [JS functions](js-guide.md) for runtime-defined
behavior.

The domains in `aggregates/`, `projections/orders.go` and
`reactors/fulfillment.go` are **examples**, not part of the platform — they
register only under `--tutorial`, and this guide uses them as worked
illustrations of what your own Go domain would look like.

## Layout

| package | role |
| --- | --- |
| `events` | append-only event store (`events.db`): streams, global positions, checkpoints, dead letters, meta kv, read-path upcasting |
| `decider` | the Decider pattern + registry (fold → decide → append) |
| `aggregates` | the **example** domain deciders (task, order) — registered only under `--tutorial` |
| `consumers` | checkpointed poll engine shared by projections, reactors, effect functions |
| `projections` | the `Projection` interface and write-guard helper, plus the example `tasks`/`orders` projections (`--tutorial`) |
| `reactors` | durable event→command mapping (sagas): the generic tier, plus the example fulfillment saga (`--tutorial`) |
| `gateway` | the command HTTP route |
| `caller` | who is calling: a signed-in record's role, subject id and actor, worked out in one place |
| `writeguard` | rejects out-of-band writes on projection-owned collections |
| `outbound` | the hard-bounded HTTP client behind `$http`; usable from Go too |
| `functions` | the JS runtime (goja): effects, projections, deciders, schema reconcile, dry-run |
| `migrations` | PocketBase Go migrations — collections-as-DDL for Go read models (this repo's are the examples', registered under `--tutorial`) |
| `host` | the whole program as a function, `host.Run(host.Options{...})`: the stock `main.go` is one call to it, and so is yours (see [Your own program](#your-own-program)) |

## Converting a domain from JS to Go

Every domain that starts as JS functions can move to Go later — this is a
deliberate, supported progression: prototype fast with hot-reloadable JS,
then graduate the proven domain to a compiled Go aggregate once its rules
have settled. Whether a given tier has a direct Go counterpart determines
what "converting" actually involves:

| JS side | Go equivalent | What converting means |
| --- | --- | --- |
| Decider (tier 3) | `decider.Decider[S]` | Structural peer — port `initialState`/`decide`/`evolve` to a typed state struct, then `decider.Register(registry, "yourAggregate", YourDecider())` at bootstrap |
| Projection (tier 2) | `projections.Projection` | Structural peer — port `project()` to `Apply`; the `//@schema` collection becomes an ordinary PocketBase migration instead |
| Reactor (tier 4) | `reactors.Reactor` | Structural peer — port `reactTo()` to `React()`; both dispatch through the same `reactors.Dispatch` |
| Effect (tier 1), `//@trigger event` | no named type | Implement `consumers.Consumer` directly and register it with the engine — there's nothing to port *to*, just a Go type doing the same job |
| Effect (tier 1), `//@trigger http` | no named type | Add a route directly via `core.ServeEvent.Router`, same as this project's own routes (`gateway/gateway.go`, `ops.go`) |
| Effect (tier 1), `//@trigger cron` | no named type | Call `app.Cron().Add(...)` directly in your bootstrap code |

Decider/projection/reactor are true peers because both languages end up on
the same registry/engine underneath — a JS decider and a Go decider are
indistinguishable to the rest of the system. The effect tier's three
triggers have no Go counterpart to port *to*: they are named JS concepts
only because a `.js` file has no other way to reach `Consumer` registration,
the router, or the cron scheduler. Go code already has direct access to all
three, so there's nothing to convert — just write the Go call directly.

**Register your own domain at bootstrap, not in the example wiring.** The
platform ships no aggregates or projections of its own:
`aggregates.RegisterAll` and `allProjections` are the *examples'*
registration and both are gated behind `--tutorial` (`host/host.go`,
`host/projection_cmd.go`). Adding your decider or projection inside either means
it only loads when the tutorial flag is set. Register yours from your own
program's `Register` hook instead ([Your own program](#your-own-program)).

**A word of caution on scope**: converting a decider is a rewrite, not a
migration. There is, deliberately, no automatic JS→Go transpiler — the
generated JS skeleton was always a starting point whose actual rules the
author wrote by hand, and that authored logic is exactly what has to be
re-expressed in Go, not mechanically translated. Use the live JS file as
your reference while writing the Go version, dry-run and test the Go
version independently, and only then remove the JS file — the registry
refuses a name collision between a JS and a Go decider, so a partial
migration is caught immediately rather than silently.

**`pocketcqrs schema import --lang go`** scaffolds the Go starting point
directly from an EventModeling document, alongside the existing (default)
JS output — same model, same validation, second output language. It writes
one file per decider/projection/reactor, each aggregate as its own package
in its own directory (`<out>/<package>/`, the package named after the
aggregate). Inside a Go module it also writes `<out>/register.go`, which
wires all of it into a program of your own ([Your own program](#your-own-program));
outside one it prints the registration lines instead. This is scaffolding for a document you're
importing fresh, not a converter for an existing hand-written JS file: the
same "starting point, not a translation" caveat above applies to its output
exactly as it does to the JS scaffolder's.

Two folds worth knowing about before you rely on the generated Go: a
`//@schema date` field becomes `events.Date`, which reads a calendar date
(`2026-09-15`), an RFC 3339 date-time or PocketBase's own layout, and writes
a calendar date back as one (its `Time` is the instant, `IsDay` says which it
was). It was `time.Time`, which read RFC 3339 only, so a model's own dates
didn't fold. And the generated reactor's dispatched
command payload is `ev.Data` untouched (matching the JS scaffolder's
`Object.assign({}, event.data)`, field-for-field) — this only differs if an
event's stored `Data` is nil rather than `{}`, which nothing in this
codebase's own event construction currently does.

See [js-guide.md](js-guide.md) for the JS-side detail on each tier.

## A Go decider

```go
package aggregates

import (
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

type taskState struct {
	Exists, Completed bool
	Title             string
}

func Task() *decider.Decider[taskState] {
	return &decider.Decider[taskState]{
		InitialState: func() taskState { return taskState{} },
		Decide: func(cmd decider.Command, s taskState) ([]events.NewEvent, error) {
			switch cmd.Name {
			case "CreateTask":
				if s.Exists {
					return nil, errors.New("task already exists")
				}
				return []events.NewEvent{{Type: TaskCreated, Data: ...}}, nil
			// ...
			}
		},
		Evolve: func(s taskState, ev events.Event) (taskState, error) {
			switch ev.Type {
			case TaskCreated:
				s.Exists = true
			}
			return s, nil
		},
	}
}
```

Register with `decider.Register(h.Registry, "task", Task())` from your
program's `Register` hook, on the registry the bootstrap builds
([Your own program](#your-own-program); `aggregates.RegisterAll` does exactly
this for the two example aggregates, and `examples/gohost` calls it). The registry
handles concurrency: it loads the stream, folds `Evolve`, calls `Decide`,
and appends at the expected sequence — a stale fold is retried by the
caller on `events.ErrConcurrency` (gateway → 409).

Deciders are pure: they return events, never touch the app or the store.
Side effects belong to downstream consumers.

### The calling actor: `Command.Actor` / `Command.Now`

`cmd.Actor` is the authenticated caller's id: their PocketBase auth record's, or
what its `--cqrsSubjectField` holds where the deployment names one (then
`<collection>:<record id>` for a caller whose record has none; empty for an
anonymous or meta-less call); `cmd.Now` is the same stamped timestamp
the registry records into the produced events' metadata — both populated by
`Register[S]` from the `meta` map `HandleWithMeta`/the gateway supply,
mirroring exactly what a JS decider's `command.actor`/`command.now` binding
already receives ([js-guide.md](js-guide.md#deciders-tier-3)):

```go
case "GrantRotaPermission":
	if cmd.Actor == "" || !s.PermissionHolders[cmd.Actor] {
		return nil, errors.New("actor lacks permission")
	}
	// ...
```

Use `cmd.Actor` for authorization the same way a JS decider does — checking
who's calling against folded state — and `cmd.Now` instead of `time.Now()`
for anything time-stamped, for the same determinism reason JS deciders are
barred from `Date` entirely: a Go decider *can* call `time.Now()` (nothing
stops it), but doing so breaks the same replay-reproducibility guarantee, so
treat the ban as a convention worth keeping even though the compiler won't
enforce it.

`cmd.Provenance` is a separate, narrower signal: empty for everything the
gateway and local reactors produce today, and set only by a trusted local
write path that has verified a command's causal chain crossed a trust
boundary (e.g. a federated peer deployment, once that exists; the
federation trust model is still an open question). Do
**not** infer trust from `cmd.Actor`'s `"reactor:<name>"` prefix — that
string only says which reactor produced the command, unconditionally, and is
identical whether the reactor reacted to a purely local event or one that
originated at an independently-administered peer. A decider that wants to
grant reactor automation elevated trust should check `cmd.Provenance`
instead: it is empty unless something explicitly vouched for the command's
origin.

A third shape, `"extcall:<name>"`, marks a command dispatched over the HTTP
gateway by a recognized **external-caller** identity — a record in the auth
collection named by `gateway.Config.ExternalCallerCollection` (e.g.
`pocketcqrs-extensions`' `extcaller`), not a plain user id or a local
reactor. Like `"reactor:<name>"`, this is derived server-side from the
authenticated caller's own collection membership, never from anything the
request supplies — a caller cannot claim this label without holding the
credential for a record already in that collection. Treat it the same way
as `"reactor:"`: a naming convention for observability
(`events/stats.go`'s `ReactorFlows` recognizes both prefixes), not a trust
marker — check `cmd.Provenance` for that, exactly as above.

### A stream that continues another

A stream that would grow for ever can be split, by year say. Three fields of
`decider.Decider` say how; the schema's `continues` and `carriesTo` generate them.

```go
Continues:    map[string]string{"OpenYear": "previousId"}, // command: its payload's field
CarriesTo:    map[string]string{"YearClosed": "nextId"},   // event: its data's field
StateVersion: "1", // change it whenever State or Evolve changes
```

- Until the older stream is closed, a decision on the new one replays both.
- Closing it keeps its state at sequence 0 of the new stream, and a replay starts
  there. The closed stream refuses every command, and is kept.
- A sequence 0 is written once. After `StateVersion` changes, streams already
  brought forward replay the older ones too, until they are closed themselves,
  which writes a fresh state for the next: right, but slower until then.
- `State` must read back from its own JSON: an unexported or `json:"-"` field is
  refused at closing.

## A Go projection

```go
type tasksProjection struct{ app core.App }

func (tasksProjection) Name() string          { return "tasks" }        // durable checkpoint key
func (tasksProjection) Collections() []string { return []string{"tasks"} } // write-guarded

func (p tasksProjection) Apply(ctx context.Context, ev events.Event) error {
	ctx = writeguard.MarkInternal(ctx) // projection writes pass the write-guard
	// fold ev into the collection; MUST be idempotent (at-least-once delivery)
}
```

Register it in the list that drives engine registration, the write-guard set
and `projection rebuild` — one list for all three, so a projection cannot be
consuming events while its collections sit unguarded. `allProjections`
(`projection_cmd.go`) is that list, but it returns nothing unless
`--tutorial` is set, because every Go projection in this repo is example
content; add yours unconditionally rather than inside that branch. The target
collection is created by a **PocketBase Go migration** in `migrations/`
(collections-as-DDL), not by the projection.

Make it a `consumers.Committer` so each event's writes and its position
commit in one `data.db` transaction (the generated Go projections do this):

```go
func (p tasksProjection) Commit(ctx context.Context, ev events.Event) error {
	return projections.Commit(ctx, p.app, p.Name(), ev.Position, func(tx core.App) error {
		return tasksProjection{app: tx}.Apply(ctx, ev) // write through tx
	})
}
func (p tasksProjection) Checkpoints() consumers.CheckpointStore { return projections.Positions{App: p.app} }
```

The engine then calls `Commit` instead of `Apply` and reads the position from
`data.db`; a projection with none there yet carries on from the one it kept
in the engine's store.

Rebuild with `pocketcqrs projection rebuild <name>` (or the admin API): it
records a request, and the running server's engine wipes, resets the
checkpoint and replays, so it stays the only thing that runs the projection.
An embedder wires the same: set `Engine.Rebuilds` (a
`projections.NewRebuildRequests(app.DB())`) and `Engine.Wipe`
(`projections.Wipe(app)`) before starting the engine.

## A reactor (saga)

```go
type fulfillment struct{}

func (fulfillment) Name() string { return "fulfillment" } // checkpointed as "reactor:fulfillment"

func (fulfillment) React(ev events.Event) []reactors.Reaction {
	if ev.Aggregate != aggregates.OrderAggregate || ev.Type != aggregates.OrderConfirmed {
		return nil
	}
	payload, _ := json.Marshal(map[string]string{"title": "fulfil order " + ev.AggregateID})
	return []reactors.Reaction{{
		Aggregate: aggregates.TaskAggregate,
		ID:        "fulfill-" + ev.AggregateID, // deterministic id = idempotency
		Command:   decider.Command{Name: aggregates.CmdCreateTask, Payload: payload},
	}}
}
```

(`reactors.Reactor` is the interface: `Name()` + `React(ev) []Reaction`;
`reactors.AsConsumer(reactor, registry, logger)` adapts it to the engine.)

Reactors are durable consumers mapping committed events to follow-up
commands, dispatched **through the registry** — reactions become events like
everything else, with `causationId`/`correlationId` metadata and
`actor=reactor:<name>`. A target's refusal is logged and skipped (use
deterministic target ids so retries are no-ops); any other failure (a write
clash, a stream that fails to load or fold, a failed append) is retried by
the engine with growing gaps (1s doubling to 5 min) for `--cqrsReactionRetryFor`
(an hour by default), then kept as a dead letter, said at WARN; a reaction
for an erased data subject is kept at once, since no retry can succeed. The
retry is written to the event store at the first failure (v0.42.0), so the
reactor goes on at once, and a restart forgets neither the retry nor its time. Replay a dead letter once its cause is mended:
`deadletter retry`, the dashboard or the admin API, oldest first. An
embedder of the engine sets `engine.DeadLetters` (the event store) for this;
without it a failing reaction is retried every pass, for ever.

Reactions bound for one stream run in the order of their events, whichever
reactor makes them (v0.42.0): the engine takes its reactors through the log
together, one event at a time. A failing reaction holds the streams its event
had not yet reached, and only later reactions to those wait: every other
stream goes on. One waiting behind a reaction still being retried goes in the
same pass that settles it; one behind a kept letter is kept behind it at once,
naming it. A refusal holds nothing. A reactor added later, starting at the
beginning of the log, catches up before the others go on. Replay in order: a
later letter's replay is refused while the one ahead is pending, and
`retry all` goes by event position. A reactor consumer of your own asks
`consumers.Held` before each reaction and wraps a failure in
`consumers.Hold`, as `reactors.Dispatch` does.

## Calling out from Go

The `outbound` package is the same bounded client that backs the JS `$http`
binding, exported so Go reactors, consumers and out-of-process components
share one implementation of the guardrails rather than each growing their own.

```go
client, err := outbound.New(outbound.Config{
    AllowedHosts: []string{"api.example.com"}, // exact hosts, no wildcards
    Timeout:      3 * time.Second,
    MaxInFlight:  16,
    MaxBodyBytes: 1 << 20,
})
resp, err := client.Do(ctx, outbound.Request{Method: "POST", URL: "...", Body: "..."})
```

It enforces the allow-list before any I/O, re-checks the **resolved IP** at
dial time (link-local always refused, private ranges only with
`AllowPrivate`), never follows redirects, makes exactly one attempt, and caps
both concurrency and response size. Refusals are distinguishable:
`errors.Is(err, outbound.ErrHostNotAllowed)` and friends.

**Be honest about what this is.** For Go callers it is a *convention*, not an
enforcement — Go code can always reach `net/http` directly, and nothing stops
it. The enforcement is real only for the JS tiers, where the binding is the
only door. Use it anyway: a Go consumer that calls out without a timeout or a
cap is the blast radius the primitive exists to bound, and the fact that the
compiler won't stop you is not a reason to reimplement the same six rules
slightly differently.

A call that needs its answer recorded, tried again when it fails and given up
when it keeps failing is what `extcaller` is for. `h.CallOut(name, retry,
rules...)`, from `Options.Serve`, runs one inside your own program: a rule's
`Call` is any Go function (git, DNS, a program to run), and its answer goes to
your own deciders. See the README, "extcaller".

Same rule as JS about **where** it may run: downstream of committed events
only. A `Decide` or `Evolve` that reaches the network destroys replay
reproducibility, which is the guarantee everything else rests on.

## Your own program

A Go domain is compiled into the program that registers it, so it needs a
program of its own. That program lives in **your own repository** and depends
on pocketcqrs as a module version: never a copy or a checkout of pocketcqrs's
source, so an upgrade is a version bump. (The tutorial's `task` and `order` are
the only domains in pocketcqrs's own source.) It is still one binary: the
whole of pocketcqrs (every flag, every command, `serve`) with your domains
compiled in.

### Start one

```sh
pocketcqrs init go example.com/tickets --model tickets.eventmodel.json
cd tickets
go mod tidy
go build
./tickets serve
```

`init go` writes a new directory (it refuses one that is not empty):

| file | what it is |
| --- | --- |
| `go.mod` | pocketcqrs **required** (the library) and a **tool** (the code generator, Go 1.24's `tool` directive), so one version pins both |
| `model/<document>.json` | your EventModel document |
| `generate.go` | `//go:generate go tool pocketcqrs schema import model/... --lang go --out domain --force` |
| `domain/` | generated from the document: one package per aggregate, and `register.go` with the wiring |
| `main.go` | `d := domain.New(); host.Run(host.Options{Register: d.Register, Serve: d.Serve})` |
| `Dockerfile` | a single static binary, data in `/data` |

The version required is the one the `pocketcqrs` that ran `init` was built
from, or `--version vX.Y.Z`. To try an unreleased pocketcqrs, `--pocketcqrs
<checkout>` adds a `replace` onto it: remove that before you commit, or your
repository depends on pocketcqrs's source again.

### Change and upgrade

```sh
# after editing the document
go generate ./...
# a new pocketcqrs: the generator and the library move together
go get -tool github.com/jamestryand/pocketcqrs@v0.21.0
go generate ./...
```

**Commit the generated code** (`domain/`), as Go convention does: the build
needs no generator, and a review shows what a document or version change did.
Do not edit it; it is overwritten. A rule the document leaves to you (a hook,
a hand-written projection) is generated as a `.go.example` beside the file:
copy it to a `.go` file of its own and write the rule there, where `go
generate` never touches it. A read model removed from the document leaves its
old files behind: delete them.

### What the generated wiring does

`schema import --lang go` run inside a Go module (a `go.mod` in the output
directory or above it) also writes `register.go` and the document it embeds.
Outside a module it writes only the aggregates and prints the lines instead.
`Register` (for `host.Options.Register`):

- **Command permissions.** `h.DeclareCommands` enforces the document's
  `requiredRole`, `fieldGatedRole`, `requiredOwnership` and `scope` at the
  gateway beside the JS deciders' `//@authorize` lines. A hot reload, which
  replaces only the JS table, keeps them. A command no document names stays
  allowed. The same call has the gateway refuse (`400`) a request without a field
  the document needs, or naming another id than the one in the address
  ([what a request must carry](schema.md#what-a-request-must-carry)).
- **Read models' collections.** `h.EnsureCollections` creates them, and adds
  later columns, the way a JS projection's `//@schema` is reconciled: additive
  only, typed (`text`, `number`, `bool`, `date`, `json`; a personal-data
  column is `text`). Their record API is superusers only: a compiled-in read
  model is read through its read route.
- **Deciders, projections, reactors.** Each decider is registered (protected,
  with `h.WirePII`, when it carries personal data; that needs
  `KMS_FACADE_URL`). Each projection goes through `h.AddProjection`, which
  write-guards it and makes it rebuildable. Each reactor goes through
  `h.AddReactor`, which registers it only on the writer.
- **Searches** by a personal field (`match` filters): a `search.db` in the
  data directory, keyed by `KMS_INDEX_KEY`.

`Serve` registers every read model's route (`GET /api/cqrs/rm/{collection}`,
and `POST` with the same terms in a JSON body, the way to send a search by a
personal field; see the [gateway reference](reference/gateway.md#read-models)),
which checks the role the document gives it, and self-access where the
document declares it. Nothing generated names a source of messages (no
schedule, URL or credential): those are configured outside the program.

### What stays yours

`main.go` is where your own parts go, around the generated ones:

```go
func main() {
	d := domain.New()
	host.Run(host.Options{
		Register: func(h *host.Host) error {
			if err := d.Register(h); err != nil {
				return err
			}
			// who may erase whom is the program's own rule
			h.AuthorizeSubjectCommand = func(re *core.RequestEvent, command, id string, payload []byte) (bool, error) {
				return h.OwnRole(re.Auth) == "operator", nil
			}
			return nil
		},
		Serve: d.Serve,
	})
}
```

The hooks of `host.Options`:

| hook | runs | for |
| --- | --- | --- |
| `Commands` | at start-up | extra commands on the command line |
| `Register(h *host.Host)` | once per process, after the event store, registry and engine exist and before the JS functions load (step 2 below) | the generated `Register`, and anything else registered |
| `Serve(se, h)` | inside `OnServe`, after the platform's routes, before the node listens (step 8) | the generated `Serve`, and anything else served |

- **Erasure.** The stock program refuses every `dataSubject` command. A
  document's `dataSubjects.erasure` (through `DeclareCommands`) admits
  `RequestErasure`; `h.AuthorizeSubjectCommand` decides the rest
  (`EraseSubject`, a module's holds and approvals). Set neither and erasure
  stays refused. Either set: a superuser passes.
- `h.OwnRole`/`h.OwnSubjectID` read the caller as the gateway does;
  `h.Context` lives as long as the process; `h.OnClose` closes something at
  shutdown. Hand-made collections can still be PocketBase migrations
  (`migrations.Register`, before `Run`).
- `Register` runs for one-shot commands too (`superuser upsert`, `projection
  rebuild`), since they bootstrap the app: anything it needs, such as
  `KMS_FACADE_URL`, must be set for those as well.

`host.Options` and `host.Host` are the extension contract: what they export
stays compatible within a minor version, and a change is named in the
CHANGELOG.

`examples/gohost` is the tutorial's version, inside this repository because
it uses the tutorial's own `task` and `order`: it wires them by hand, as a
program would without a document to generate from. The smoke suite runs it,
and also builds a program with `init go` in a directory outside this
repository.

## Bootstrap order (host.Run)

1. `RunAppMigrations` — collections-as-DDL before anything touches them
2. open `events.db` → registry with Go deciders → consumers engine
3. `functions.LoadDir` → validate JS deciders → register validated ones
4. `store.SetUpcaster(BuildUpcaster(validated))` — store-level upcasting
5. `ReconcileSchemas` — JS projection schemas (additive, two-pass)
6. engine: Go projections → JS projections → reactors → effect functions. This is the order
   each runs in a pass, not a guarantee: each consumer reads to the head as it is when its turn
   comes, so a later one can be ahead of an earlier one. Never decide from another consumer's
   output.
7. write-guard over all projection-owned collections; cron jobs
8. gateway + `/api/fn` + `/api/cqrs/admin/reload` routes on serve

## Testing

- Deciders: pure unit tests over `Decide`/`Evolve` (see `aggregates/*_test.go`).
- Registry/store: real `events.Open` on a temp file.
- Projections/reconcile: `github.com/pocketbase/pocketbase/tests` —
  `tests.NewTestApp()` gives a full app with temp data dirs.
- Smoke: `go test -tags=smoke ./smoke/...`, in CI and before every release.
