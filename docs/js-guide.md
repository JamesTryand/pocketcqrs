# JS guide

User-defined JavaScript functions live in `pb_functions/` (configurable with
`--functionsDir`). Every `.js` file declares its role with `//@` directives in
its **leading comment lines** — directives after the first non-comment line
are ignored. Files without directives are ignored (logged).

Functions are **trusted, owner-authored code** running in-process (goja).
There is no multi-tenant isolation; see the trust-model note in
[contributing](contributing.md).

Planning to move a domain to Go once its rules settle? See
[Converting a domain from JS to Go](go-guide.md#converting-a-domain-from-js-to-go)
for what maps directly and what doesn't.

## The four tiers

| tier | role | triggers | determinism rules | bindings |
| --- | --- | --- | --- | --- |
| 1 — effect | integrate, serve HTTP, run on a schedule | `event`, `http`, `cron` | none required (best-effort) | `console`, read-only `pb`, `$http`† (**not** on `http`) |
| 2 — projection | fold events into collections | `projection` | replay-deterministic: `Math.random` is seeded per event; use `event.created` for time | `console`, read-only `pb` of **its own** collections |
| 3 — decider | the write side of an aggregate | `decider` | strict: no `Math.random` (throws), no `Date`, **no `pb`** | `console` only |
| 4 — reactor | map events to **commands** (sagas, bridges) | `reactor` | `Math.random` seeded per event, so a **redelivery** decides the same thing twice; **no `pb`** | `console`, `$http`† |

† only when the server was started with `--cqrsAllowOutboundHTTP`; absent
otherwise. Goes to **`event` and `cron` functions and to reactors** — not to
`//@trigger http` functions, which are request-driven, and **never** to tiers
2 and 3 whatever the flags say. See
[Calling out](#calling-out-http-event-cron-and-reactor-functions).

There is deliberately **no write binding** anywhere: state changes must go
through the command API so they become events (the write-guard enforces it).
A reactor is the closest thing to an exception and proves the rule — it
causes writes, but only by returning a **command** that the decider registry
adjudicates, never by appending.

## The `pb` read binding (tiers 1–2)

```js
var rec  = pb.findRecord("tasks", "r1");              // one record by id, or null
var rows = pb.query("tasks", "completed = false", 100); // PocketBase filter; limit <= 500 (invalid values fall back to 100)
```

Records come back in PocketBase's public-API shape.

**A projection reads only the collections it declares** with `//@schema`; a read of any other
throws, and the projection blocks at that event. Its own rows are a fold of the events it has seen,
so reading them back is deterministic. Another read model is someone else's fold, at whatever point
that fold had reached, so a rebuild could come out different: take those facts from the events they
come from (declare another `//@schema` to keep them). In a dry run the reads are served from the
rows simulated so far; there `findRecord` finds nothing (a simulated row has no record id), so read
your own rows back with `query` on the key, using `field = 'value'` terms joined by `&&`.

**A reactor has no `pb`.** Which command to send is a write-side decision, and a read model lags:
put the facts the rule needs on the triggering event, and let the target decider refuse what
doesn't hold.

## Calling out: `$http` (event, cron and reactor functions)

**Off by default.** The server must be started with `--cqrsAllowOutboundHTTP`,
and every destination must be named with `--cqrsOutboundHost`. Without the
flag, `$http` does not exist anywhere and nothing about the runtime changes.

**`//@trigger http` functions do not get it**, even though they are effect-tier
like `event` and `cron`. They are the only path driven by an inbound *request*.
The consumer engine applies its consumers one at a time, so outbound
concurrency from the event and cron paths is bounded by how many consumers
exist; N simultaneous callers of `/api/fn/x` make N VMs, each able to block on
a third party — which is the starvation the in-flight cap exists to prevent,
reachable unauthenticated under `--cqrsAllowAnonymous`. **A route that needs a
third party should record an event and let an effect or reactor make the
call**, which also makes the outcome durable and retryable instead of tied to
one request that may already have timed out.

```js
//@trigger event OrderPlaced

const res = $http.fetch({
  method: 'POST',                                   // default GET
  url: 'https://api.example.com/notify',
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify({ order: event.aggregateId }) // a string; stringify yourself
});

if (res.status >= 400) { throw new Error('notify failed: ' + res.status); }
```

`$http.get(url)` and `$http.post(url, body)` are shorthands for the same
thing. A response is `{ status, headers, body }` — `body` is always a string,
and a non-2xx is a **response, not an error**: only a call that did not
complete throws.

### Why it is deliberately small

| bound | behaviour |
| --- | --- |
| allow-list | Deployment-wide, from `--cqrsOutboundHost`. Exact hostnames, no wildcards. An **empty list permits nothing** — "no entries" is not "no restriction". |
| address check | The **resolved IP** is checked again at dial time, so a hostile resolver cannot aim an allow-listed name at loopback or at `169.254.169.254`. Link-local is refused with no override; loopback and private ranges need `--cqrsAllowPrivateOutbound`. |
| redirects | **Never followed.** A 3xx comes back to you; follow it yourself and the new URL is checked like any other call. |
| timeout | 3s per call, under the 5s function budget, so **one** slow call fails as a catchable error rather than a VM interrupt. **This is a per-call bound, not a per-function one**: the 5s budget is armed once per execution, so two sequential slow calls exhaust it and the function *is* interrupted. A function's worst-case wall clock is therefore 5s + 3s — the budget cannot cut short a call already in flight, only the call after it. Chain calls sparingly. |
| retry | **None.** One attempt. An uncaught throw dead-letters, and the checkpoint still advances — the same failure model effects already had. |
| concurrency | A process-wide cap on in-flight calls. Over it, a call waits out its own deadline and then fails, so one chatty domain cannot starve the process. |
| body size | Capped, and exceeding the cap is an **error, never a silent truncation**. |

The allow-list is global rather than per-function on purpose. Function code
is hot-reloadable and has no code-review gate, so a per-function list would
be written by whoever wrote the call it authorises.

### Two things to know before using it in a reactor

- **A dry run does not call out.** `mode=reactor` and the Functions editor
  install a stub that refuses and tells you what would have been sent. A
  preview must not have side effects, for the same reason `mode=projection`
  reads through an isolated fixture.
- **A crash-window redelivery may dispatch something different.** Normally a
  redelivered reactor dispatches an *identical* command, which the target
  decider rejects as a duplicate ("already exists") — that is what makes
  at-least-once safe. A reactor whose decision depends on a third party's
  answer can dispatch a *different* command the second time, and a duplicate
  check will not recognise it. Prefer commands your decider treats
  idempotently, and keep the reaction's target id derived from the event.

Anything heavier — retry policy, circuit breakers, per-service configuration,
response→command mapping — is deliberately not here. Core provides the door;
see the `pocketcqrs-extensions` project for the traffic system.

## The `event` binding (tiers 1–2)

```js
event = {
  position,     // global log position (catch-up order)
  id, aggregate, aggregateId, sequence,
  type,         // e.g. "TaskCreated"
  data,         // parsed JSON payload
  version,      // event schema version (after store-level upcasting)
  created       // commit timestamp
}
```

## Effect functions (tier 1)

### On events

```js
//@trigger event TaskCreated TaskCompleted
console.log("[audit] " + event.type + " " + event.aggregateId);
```

Delivery is **durable and at-least-once**: each function is a checkpointed
consumer of the log and replays missed events after a restart. A throwing
function is **dead-lettered** — the failure is captured with the full event
envelope and the checkpoint advances (poison never blocks the log). See the
[deadletter CLI](reference/cli.md#deadletter): fix the code, then
`pocketcqrs deadletter retry all` re-delivers through the *current* code.

An effect function runs **off the engine's pass**, so a slow `$http` call
never holds up the projections behind it: the engine's delivery only records
the work in `outbox.db` (beside the other stores, master only), and the
outbox worker runs the function, the current code after a reload, as soon as
it is recorded. Still one attempt; a throw still dead-letters.

### On HTTP

```js
//@trigger http
function handle(request) {
  // request: { method, path, query, headers, body, bodyText, auth }
  return { message: "hello" };
  // or: return { status: 201, body: {...}, headers: { "x-foo": "bar" } };
}
```

Served at `GET|POST /api/fn/<basename>` (`hello.js` → `/api/fn/hello`).
Requires auth unless `--cqrsAllowAnonymous`; `request.auth` carries the
caller (`{id, collection, subject}`) or is null. `id` is their record's.
`subject` is the id an owner is compared with, in read rules and commands
alike: what `--cqrsSubjectField` holds (`""` for a caller without one), or the
record's id where no field is named. Use `subject` to ask whose something is.

### On a schedule

```js
//@trigger cron */5 * * * *
console.log("tick " + job.firedAt); // job: { name, firedAt }
```

Standard 5-field cron expressions, registered on PocketBase's cron service.
Cron failures are logged only (there is no event delivery to dead-letter).

## Projections (tier 2)

```js
//@trigger projection notes on NoteCreated NoteTextChanged NoteArchived
//@schema notes noteId:text text:text archived:bool
//@key noteId
function project(event) {
  if (event.type === "NoteCreated") {
    return { upsert: { key: event.aggregateId, fields: { text: event.data.text, archived: false } } };
  }
  // ...
}
```

- `//@schema <collection> <field>:<type> ...` declares the output collection.
  It is materialized at boot **additively** (create missing collections/fields,
  never drop or retype); writes are write-guarded regardless. Reads default to
  public, overridable deployment-wide with `--cqrsSchemaDefaultRule` or
  per-collection with [`//@rule`](reference/directives.md#rule-collection-value).
  The rule follows the declaration on every reconcile, so a changed rule
  reaches a collection that already exists.
  Field types: `text | number | bool | date | json | relation(<collection>)`.
  Relations wire by target collection name (single, `maxSelect: 1`).
- `//@key <field>` is the idempotency key: upserts find-or-create by it, and
  it gets a unique index. Required.
- **Multiple collections**: repeat `//@schema` (+ its `//@key`) per file.
  Each `//@key` pairs with the most recent `//@schema`. Ops then need a
  `collection` attribute (see below).
- `project(event)` returns row ops:
  - `{ upsert: { key: <keyval>, fields: {...} } }` — merge into the keyed row
  - `{ delete: <keyval> }` — remove the keyed row (no-op if absent)
  - an array of those — or nothing (`undefined`/`null`) for "no-op"
  - optional `"collection": "<name>"` on any op — **required** when the file
    declares more than one schema (ambiguous/undeclared ops block the
    projection at the failing event)
  - `id`, `created`, `updated` and the key field itself may not be set in
    `fields`

**Determinism**: replays must produce the same rows. `Math.random` is
replaced by a PRNG seeded from the event position; use `event.created` for
time. Prefer **recompute-over-increment** (`orders_by_customer.js` recomputes
from its own rows instead of `n+1`) — it keeps replays and dry-run diffs
clean. A failing projection **blocks** at the failing event (correctness over
progress); fix the code and [rebuild](reference/cli.md#projection) or let it
catch up.

**One transaction per event.** An event's ops and the projection's position
commit together in one PocketBase transaction in `data.db` (the position is
kept beside the rows, in `_cqrsPositions`), so an event is never applied half,
or applied and then applied again because the position didn't land. A
projection that kept its position in `events.db` before carries on from it.

## Deciders (tier 3)

```js
//@trigger decider note
//@handles NoteCreated NoteArchived
//@transform NoteCreated 1 2

function initialState() { return { exists: false, text: "", archived: false }; }

function decide(command, state) {
  // command: { name, payload, now, actor, provenance }
  switch (command.name) {
    case "CreateNote":
      if (state.exists) throw new Error("note already exists");
      return [{ type: "NoteCreated", data: { text: command.payload.text } }];
    // throw = domain rejection (400)
  }
}

function evolve(state, event) {
  // event: { type, data, version } — already upcast to the latest version
  if (event.type === "NoteCreated") { state.exists = true; state.text = event.data.text; }
  return state;
}

function transform_NoteCreated_1_to_2(data) { data.priority = data.priority || 0; return data; }
```

- Registered into the same registry as Go deciders; a name collision with a
  built-in aggregate is refused.
- `//@handles` must cover every event type in existing streams (checked at
  boot and on reload).
- `decide` returns `[{ type, data, version? }]` (default version 1).
  `command.now` is stamped by the registry and recorded in the produced
  events' metadata — the time the decider saw is part of history.
- **Validation**: at boot (and on hot reload) every existing stream of the
  aggregate is folded through `evolve`; a failing or under-declared decider
  is refused (kept out, system keeps serving — or aborts boot with
  `--cqrsStrictBoot`).
- **Versioning contract**: events evolve append-only — properties may be
  added, never removed; a `//@transform <Type> <from> <to>` upcaster converts
  the previous version; a significantly different shape is a **new event
  type**. Transforms are applied at the store's read path, so *every*
  consumer (deciders, projections, effects) sees the latest version.

## Reactors (tier 4)

```js
//@trigger reactor TaskCompleted
//@dispatches note/CreateNote

function reactTo(event) {
  return [{
    aggregate: 'note',
    id: 'completed-' + event.aggregateId,   // deterministic: see below
    command: 'CreateNote',
    payload: { text: 'task ' + event.aggregateId + ' was completed' }
  }];
}
```

A reactor is a durable consumer that maps a committed event to **commands**,
never to a direct append — the same shape the Go `reactors` package uses
(both tiers share one `reactors.Dispatch`). It is the closest thing to a
write binding this project has, and it proves the rule rather than breaking
it: a reactor causes a write only by asking the decider registry, which can
still refuse.

- `reactTo(event)` **returns** dispatch descriptors instead of calling a
  `dispatch()` host binding — mirrors `project()` returning row ops and
  `decide()` returning events, keeps the function pure, and lets
  `mode=reactor` report what *would* be sent without stubbing anything out.
  Anything returned that isn't a recognisable descriptor is counted and
  discarded (a bare object sends nothing, silently, unless you look at the
  count); a descriptor missing `aggregate`, `id` or `command` fails loudly.
- **Delivery is at-least-once, so reactions must be idempotent.** The
  standard pattern, shown above: derive the target id from the source event.
  A redelivery dispatches the same command to the same id, hits a domain
  rejection ("note already exists"), and that rejection is logged and
  skipped rather than the reaction firing twice. Derive it from the
  triggering **event** (`event.id`), not its stream (`event.aggregateId`),
  when each trigger event should create its own target: keyed by the stream,
  the second event on the same stream hits "already exists" and its create is
  lost. (The example keys by stream because a task completes once.) A reactor
  acting on the aggregate that triggered it targets `event.aggregateId`
  itself, with no prefix. `Math.random` is seeded
  from the event position for the same reason — a retry has to make the
  same decision the attempt it's retrying made.

  **"Redelivery", not "replay"** — the distinction matters and this guide
  used to blur it. Reactors are *not* re-run over history: `projection
  rebuild` replays into one named projection and there is no global replay,
  so nothing re-fires a saga against the past. What does happen is
  crash recovery. The consumer engine runs `Apply` and *then* advances the
  checkpoint, so a process that dies between the two re-runs the reactor on
  the same event at startup. That is the window the seeding protects, and
  the only one.
- **Failure**: a reactor that throws is dead-lettered (like an effect
  function), not blocking. A domain rejection is logged and the consumer
  advances — a note that already exists is not a bug. Any other failure of
  the dispatched command (a concurrency conflict, a stream that fails to
  load, a failed append) is retried by the engine with growing gaps for
  `--cqrsReactionRetryFor` (an hour by default), then dead-lettered; an erased
  data subject is dead-lettered at once. The reactor goes on meanwhile
  (v0.42.0): only later reactions to the same stream, from any reactor, wait,
  and they go in event order once it applies, or are kept behind it once it
  is kept; replay those in order (`retry all` does).
  A refusal holds nothing back.
- **No schema, no barrier**: reactors declare nothing PocketBase-visible, so
  they activate in **running** mode like effect functions — no maintenance
  window for an ordinary saga edit.
- **Checkpoints**: `fn-reactor:<basename>`, deliberately distinct from Go
  reactors' `reactor:<name>` — a shared prefix would mean a shared
  checkpoint. The metadata `actor` stamped on the dispatched command *does*
  use `reactor:<name>`, because that's what the catalog's flow detection
  joins on.
- **`command.provenance`**: empty unless the event that caused this reaction
  itself carried a `provenance` in its metadata, in which case it's inherited
  onto the reaction's command — the same propagation `causationId`/
  `correlationId` already get. This is how a reactor several hops downstream
  of a federated peer deployment's event (once federation exists) still
  carries that origin forward, without the reactor itself needing to know
  anything about federation. `actor`'s `reactor:<name>` value never changes
  because of this — it always says which reactor produced the command, not
  where the causal chain started. See
  [go-guide.md](go-guide.md#the-calling-actor-commandactor--commandnow) for
  the full reasoning and the authorization guidance.
- `//@dispatches <aggregate>/<Command>...` is optional and documentation-only
  (same limits as `//@commands`), but worth adding: a dispatched command
  leaves no trace of its own in the catalog until the reaction has actually
  fired once, so a saga that has never run is otherwise invisible.
- `//@target <field>` is optional too: the event field whose value is the
  target stream's id. A reactor generated from an EventModel document declares
  it (the automation's `targetIdField`), and an export needs it.
- Dry-run before shipping: `pocketcqrs dryrun` has no CLI subcommand for
  reactors yet, but `mode=reactor` over
  [`POST /api/cqrs/admin/dryrun`](reference/gateway.md#dry-run) — and the
  dashboard's Functions page — replays matching history and reports what it
  would dispatch, with no registry installed so nothing can go out even by
  accident.

## Changing code

### Workflow

1. Change the file.
2. Dry-run it against real history (nothing is persisted):
   `pocketcqrs dryrun decider|projection <file.js> [--diff]`
3. Hot-reload: effects anytime, schema-bearing files in maintenance —
   see [getting started](getting-started.md#change-code-without-restarting).
4. Failed effect deliveries? `pocketcqrs deadletter list` → fix → `retry all`.

The same workflow runs in a browser on the ops dashboard's **Functions**
page, over the
[function-file and dry-run API](reference/gateway.md#function-files): edit,
dry run against real history, save, then reload from the System page. Saving
is never activation — and a save is refused outright if the source does not
parse or compile, because reloads are all-or-nothing and an unloadable file
would block every later reload, including the one that fixes it.

### What hot reload swaps when

| file kind | when | semantics |
| --- | --- | --- |
| event / http / cron | any mode | swapped immediately, checkpoints carry |
| reactor | any mode | swapped immediately, checkpoint carries (`fn-reactor:` key, distinct from Go reactors') |
| projection (+schema) | maintenance only | schema reconciled additively, consumer swapped, checkpoint carries |
| decider | maintenance only | re-validated, then swapped; refusal keeps old code |

A file that loses all its directives is treated as a non-function and
dropped on the next reload (same as deleting it).

## Limits (by design)

- Effect functions are at-least-once; make them idempotent.
- No `Date`/`Math.random` in deciders — time and randomness are inputs
  (`command.now`, event metadata), not ambient state.
- No automatic snapshotting; a stream folds from position 0. A stream that
  would never end can be split into periods, each closing one bringing its
  state forward to the next (`//@continues`, `//@carriesTo` in
  [directives](reference/directives.md#continues-command-field)).
- Historical commands are not persisted — validation covers the
  "prior events" half of the harness (see `dryrun extract`).
- **No outbound network access** unless the server was started with
  `--cqrsAllowOutboundHTTP`, and then only for tiers 1 and 4, only to
  allow-listed hosts, and only within the bounds above. Deciders and
  projections can never reach the network, whatever the flags say.
- No inbound sockets, no filesystem access, no `require`/module loading.
