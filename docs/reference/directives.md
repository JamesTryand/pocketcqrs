# Directive reference

Directives are `//@`-prefixed declarations in the **leading comment lines**
of a `.js` file in `pb_functions/`. The first non-comment line ends the
directive block. Unknown directives are ignored; files without any directive
are ignored (logged).

A file is **single-purpose** when it is a projection, a decider or a
reactor: those roles may not combine with each other or with event/http/cron
triggers. Event, http and cron triggers may combine freely in one file.

`reactor` is deliberately not part of that combinable group. A file declaring
both `//@trigger event X` and `//@trigger reactor X` would be two delivery
paths over one event, with two checkpoints and no sensible reading — so it
is refused by name rather than one of them being silently dropped.

---

## `//@trigger event <EventType...>`

Registers an **effect function** (tier 1) delivered once per committed event
of the given types (durable, at-least-once, dead-lettered on failure).
The script body runs per event with `event`, `console`, `pb` bindings —
plus `$http` when the server was started with `--cqrsAllowOutboundHTTP`
([JS guide](../js-guide.md#calling-out-http-event-cron-and-reactor-functions)).

```
//@trigger event TaskCreated TaskCompleted
```

## `//@trigger http`

Registers an **HTTP function** at `GET|POST /api/fn/<basename>`. The file
must define `handle(request)`.

**No `$http` here**, unlike the other two effect triggers. This is the only
function path driven by an inbound request, and request-driven concurrency is
unbounded where consumer-driven concurrency is not. A route that needs a third
party should record an event and let an effect or reactor make the call.

## `//@trigger cron <5-field schedule>`

Registers a **cron function**; the script body runs per tick with a `job`
binding (`{name, firedAt}`), plus `$http` when outbound HTTP is enabled. One
cron trigger per file; the schedule keeps its spaces:

```
//@trigger cron */15 * * * *
```

## `//@trigger projection <name> on <EventType...>`

Registers a **JS projection** (tier 2) named `<name>` (the durable
checkpoint key), delivered events of the given types. The file must define
`project(event)` and declare at least one `//@schema`.

```
//@trigger projection orders_by_customer on OrderPlaced OrderLineAdded
```

## `//@schema <collection> <field>:<type> ...`

Declares a projection output collection. Repeatable for multi-collection
projections (see `//@key` for pairing). Names must match
`^[a-zA-Z][a-zA-Z0-9_]*$` (they are interpolated into index DDL).

Field types:

| type | PocketBase field |
| --- | --- |
| `text` | text (the `//@key` field is made required when text) |
| `number` | number |
| `bool` | bool |
| `date` | date |
| `json` | json |
| `relation(<collection>)` | single relation (`maxSelect: 1`) to the named collection |

Schemas are reconciled **at boot and on maintenance reload, additively
only**: missing collections/fields/indexes are created; existing fields are
never removed, retyped or renamed (a declared/actual type mismatch is logged
and kept). Relation targets may be other declared collections (any order) or
pre-existing ones (migration-created, auth collections). A relation whose
target collection does not exist fails the reconcile.

A collection's `ListRule`/`ViewRule` defaults to public (`""`), or
`--cqrsSchemaDefaultRule` when the deployment sets one — see `//@rule` below
to override that per collection. It is kept in step on every reconcile. Writes are rejected by the
writeguard either way.

## `//@key <field>`

The projection's idempotency key: upserts find-or-create by it, and it gets
a unique index. Must be a declared field of its schema. **Exactly one per
`//@schema`, pairing with the most recent one.** A `//@key` before any
`//@schema`, a second `//@key` for the same schema, or a schema without a
key is a load error.

```
//@schema customers cust:text total:number
//@key cust
//@schema products sku:text sold:number
//@key sku
```

## `//@rule <collection> <value>`

Optional, per-collection override of `--cqrsSchemaDefaultRule` (the
deployment-wide default, see [the CLI reference](cli.md)) for a `//@schema`
collection's `ListRule`/`ViewRule` — writes stay write-guarded regardless of
either. Named by collection rather than paired positionally like `//@key`,
since `value` may itself be a multi-word raw rule expression and the
directive may appear before or after the `//@schema` it targets. `value` is
one of:

| value | resolves to |
| --- | --- |
| `public` (or omitting the directive with no deployment default set) | `""` — no restriction |
| `authenticated` | `@request.auth.id != ""` |
| `superuser` | no rule at all (PocketBase's nil): superusers only, no record-API caller |
| anything else | used verbatim as a raw PocketBase rule expression |

```js
//@schema tickets ticketId:text status:text
//@key ticketId
//@rule tickets authenticated
```

A `//@rule` naming a collection this file has no `//@schema` for is a load
error, same posture as an unpaired `//@key`. **The rule follows the
declaration**: every boot and every reload sets an existing collection's
`ListRule`/`ViewRule` to what the file (or the deployment default) now says,
and logs the change. An access rule added to the model therefore reaches a
collection that already exists. Fields stay additive-only; rules do not,
because a rule that only applied at creation left a collection as open as it
was first made. Set a rule here, not in PocketBase's admin UI: the next
reconcile puts the declared one back.

## `//@trigger decider <aggregate>`

Registers a **JS decider** (tier 3) for `<aggregate>` into the decider
registry. Collision with a built-in (Go) aggregate is refused. The file must
define `initialState()`, `decide(command, state)`, `evolve(state, event)`
and declare `//@handles`.

## `//@hand <file>` and `//@hooks <name...>`

A decider whose outcome is chosen by hand-written code (schema 3.12.0
`when: "hand"`, 3.13.0 `repeated`) names its **hand file**, a companion beside
it (`//@hand refund.hand.js`), and the **hooks** that file must define
(`//@hooks RequestRefundOutcome0`). The two files are compiled into one program,
so a hook runs in the decider's own VM with its bindings removed: it sees the
folded state and the command, and nothing else (no `Date`, no I/O, no read
models). The hand file has no `//@trigger` of its own and is never loaded on its
own. The decider does not load if its hand file is missing, or if a hook it names
is not defined. `schema import` never writes the hand file; it writes
`<aggregate>.hand.js.example`, a skeleton nothing loads.

## `//@handles <EventType...>`

Required for deciders: the event types the decider may produce or must fold.
Boot/reload validation fails if an existing stream contains a type not
declared here.

## `//@commands <Name...>`

Optional, deciders only: the commands this aggregate accepts.

It is **documentation, not enforcement** — `decide()` still adjudicates, and
an unlisted command is not rejected by the directive. It exists because
commands are the one part of a slice that cannot be recovered from the log:
events leave a trace there and can be reported empirically, commands leave
none. Without a declaration the catalog cannot list them, a schema export
cannot reproduce them, and nothing can validate a payload later.

```js
//@trigger decider note
//@handles NoteCreated NoteTextChanged NoteArchived
//@commands CreateNote ChangeNoteText ArchiveNote
```

Go deciders declare the same thing with the `Commands` field:

```go
return &decider.Decider[TaskState]{
    Commands:     []string{CmdCreateTask, CmdCompleteTask},
    InitialState: func() TaskState { return TaskState{} },
    // …
}
```

Declared commands appear in `GET /api/cqrs/catalog`, in the `catalog`
Markdown, and fill the command table of a generated domain-doc skeleton
(which otherwise stays a `TODO` row — an honest blank rather than a guess
from event names).

## `//@trigger reactor <EventType...>`

Registers a **JS reactor** (tier 4): a durable consumer that maps committed
events to **commands**. The file must define `reactTo(event)`, which returns
dispatch descriptors.

Bindings are `event`, `console`, and `$http` when outbound HTTP is
enabled (no `pb`: a read model lags, so the facts come from the event and
the target decider refuses what doesn't hold) — the reactor tier is where "call a third party, then dispatch a
command with the answer" belongs, because it is the only tier that can
dispatch at all.

```js
//@trigger reactor OrderConfirmed
//@dispatches task/CreateTask

function reactTo(event) {
  return [{
    aggregate: 'task',
    id: 'fulfill-' + event.data.orderId,   // deterministic: see below
    command: 'CreateTask',
    payload: { title: 'fulfil order ' + event.data.orderId }
  }];
}
```

**A reaction enters as a COMMAND, through the decider registry** — never as
a direct append. That is the whole point of the tier: an appended event
would be an unconditional pass-through, while a command can be refused, so
the resulting event stays a *decision*. This is the same rule the Go
`reactors` package follows, and both tiers share one implementation
(`reactors.Dispatch`) so they cannot drift.

`reactTo(event)` **returns** descriptors rather than calling a `dispatch()`
host binding, matching `project()` returning row ops and `decide()`
returning events. The function stays pure, so `mode=reactor` can report what
it *would* send without stubbing anything out.

Anything returned that is not a descriptor is **counted and logged**, then
discarded — a reactor returning plain objects sends nothing, and the count
is what says so out loud. A descriptor that is recognisably meant to
dispatch but is missing its `aggregate`, `id` or `command` fails loudly
instead.

**Delivery is at-least-once, so reactions must be idempotent.** The standard
pattern is the one above: derive the target id from the source event, so a
replay hits a domain rejection ("already exists"), which is logged and
skipped rather than dispatching twice. `Math.random` is seeded from the
event position for the same reason — a retry must decide what the attempt it
is retrying decided.

Failure semantics match the effect tier: a reactor that throws is
**dead-lettered**, not blocking. A domain rejection is logged and the
consumer advances. Any other failure of the dispatched command (a
concurrency conflict, a stream that fails to load, a failed append) is
retried with growing gaps for `--cqrsReactionRetryFor`, then dead-lettered;
an erased data subject is dead-lettered at once. The reactor goes on
meanwhile, and only later reactions to the same stream wait (v0.42.0).

Reactors declare no schema, so they **activate in `running` mode** — no
maintenance barrier for an ordinary saga edit.

The durable checkpoint key is `fn-reactor:<basename>`, deliberately *not*
`reactor:<name>`, which Go reactors use — a shared prefix would mean a
shared checkpoint. The metadata `actor` stamped on dispatched commands
*does* use `reactor:<name>`, because that is what the catalog's flow
detection joins on. Two decisions that look like one, made in opposite
directions on purpose.

## `//@dispatches <aggregate>/<Command>...`

Optional, reactors only: the commands this reactor sends.

Same reasoning as `//@commands`, and the same limits — documentation, not
enforcement. A dispatched command leaves no trace of its own; the *event* it
causes does, but only once the reactor has actually fired, so an automation
that has never run is invisible to the catalog without this. A malformed
entry is refused rather than dropped.

Declared dispatches appear on the consumer in `GET /api/cqrs/catalog`
(`kind: "js-reactor"`).

## `//@target <field>`

Optional, reactors only: the triggering event's field whose value is the id of
the stream the command goes to. A reactor generated from an EventModel document
declares it, from the automation's `targetIdField` (eventmodelschema 5.0.0), and
its `reactTo` sends to `event.data[<field>]`.

Documentation, like `//@dispatches`: `reactTo` still returns the id. It appears
on the consumer in the catalog (`target`), and `pocketcqrs schema export` needs it
to describe the automation: a reactor without it contributes no automation slice,
and the export says so.

## `//@rows <name> <key> on <EventType...>`

Optional, reactors only: gives `reactTo` the rows a set of events makes, as they
stood just before the triggering event. The file also defines `project(event)`,
which returns the same row ops a projection's does, and is called as
`reactTo(event, rows)`: the rows ordered by key, each with its key in `<key>`. A
reactor generated from an automation with `forEach` (eventmodelschema 6.5.0)
declares it.

The rows are made from the event log on each triggering event, never read from a
collection: a read model lags, and a redelivery must see the rows the first
attempt saw. The cost is one query over those event types each time, so it suits
triggers that are rare beside the rows' own events.

## `//@produces <Command> <EventType...>`

Optional, deciders only: the events a given command may append.

`//@commands` names an aggregate's commands and `//@handles` names its
events, but until this directive existed **nothing joined a pair** — so an
EventModeling export could only say "these are the commands" and "these are
the events", giving every slice the aggregate's entire event set. Declaring
the association is what lets `pocketcqrs schema export` produce a faithful
slice.

```js
//@trigger decider payment
//@handles PaymentAccepted PaymentRefused
//@commands AttemptPayment RefundPayment
//@produces AttemptPayment PaymentAccepted PaymentRefused
//@produces RefundPayment PaymentRefunded
```

Documentation only, like `//@commands`: `decide()` still adjudicates, and an
undeclared outcome is not rejected at runtime. But three contradictions
*inside the file* are refused at load, because each is cheap to catch here and
confusing later:

- `//@produces` on a file that is not a decider;
- an event that is not in `//@handles` (the decider could append something it
  can never fold back);
- a command that is not in `//@commands`, when that is declared.

List one command per line; declaring the same command twice is refused rather
than merged.

The scaffolder and the schema importer emit it automatically — the model knows
which command produces which events, so it says so.

## `//@continues <Command> <field>`

The command opens a stream that continues another of the same aggregate (a new
year of an account). `<field>` is the payload's field holding that stream's id.
The command is decided on the other stream's state, so its rules still hold; its
own stream must be new, and a stream is continued once. The first event it
returns is marked with the stream it continues, for good.

```js
//@continues OpenYear previousId
//@carriesTo YearClosed nextId
//@stateVersion 1
```

## `//@carriesTo <EventType> <field>`

The event closes its stream, and brings its state forward into the one that
continues it; `<field>` is the event's field holding that stream's id. It must be
the last event its command returns. The state is kept at sequence 0 of the
continuing stream, where nothing else can write, and a replay starts there. The
closed stream refuses every command.

The state must be plain JSON: what `JSON.stringify` drops is refused at closing.

## `//@stateVersion <version>`

The version of the state `initialState` and `evolve` make. A state brought forward
under another version is not read: the older stream is replayed instead, which is
slower and gives the same answer. Change it whenever either function changes.
Without it, the version is a hash of the whole file, so any edit counts as a
change. `schema import` writes a hash of just those two functions.

## `//@authorize <Command> <policy JSON>`

Optional, decider files only. Says who may send `<Command>`; the stock server
enforces it at the gateway (`403` otherwise). A command no `//@authorize`
names is not checked, exactly as before this existed, so a decider without
the directive behaves as it always has.

```
//@authorize CloseTicket {"RequiredRole":["operator","agent"]}
//@authorize EscalateTicket {"RequiredRole":["supervisor"],"Scope":{"ResolveCollection":"tickets","ResolveKeyField":"ticketId","ResolveSelectField":"teamId","MemberOfCollection":"teamMembers","MemberOfMatchField":"teamId","MemberOfActorField":"memberId","BypassRoles":["admin"],"Message":"only the ticket's team may escalate it"}}
```

The JSON is the command's resolved policy (package `cmdauth`'s `Policy`):
`RequiredRole`, `FieldGatedRole`, `Ownership` (ownership through a read model)
and `Scope`, with real collection and field names. The schema importer writes
it from the command's `requiredRole`, `fieldGatedRole`, `requiredOwnership.via`
and `scope` ([schema](../schema.md#who-may-send-a-command)); every declaration
a command has must hold. `requiredOwnership.stateField` is not here: the
generated decider decides it from its own state.

How it is checked:
- the caller's role is their auth record's `--cqrsRoleField` (default `role`),
  and their subject id is `--cqrsSubjectField` or the record id — the same
  fields read models' `//@rule` reads;
- a **superuser** passes;
- the policy is found whatever the case of the aggregate or command in the
  request, so a decider that reads command names loosely can't be reached
  around it;
- an anonymous caller (`--cqrsAllowAnonymous`) holds no role;
- the built-in `dataSubject` aggregate stays refused, as with no policy: who
  may erase whom is a host's own `gateway.Config.Authorize`.

Refused at load, never dropped: a line with no JSON, JSON that doesn't parse,
an unknown key, a policy that declares nothing, a command not in
`//@commands` (when that is declared), the same command twice, a `Scope` or
`Ownership` missing a name, and the directive in a file that isn't a decider.

It governs commands that come **through the gateway**. A command a reactor
sends is dispatched in-process through the registry and is not checked: the
reactor is the platform's own code, and its target decider still refuses what
its rules refuse.

It reloads with its decider (maintenance mode), and the reload report's
`commandPolicies` counts the commands now checked. A Go embedder that sets its
own `gateway.Config.Authorize` is unaffected: only the stock server reads it.

## `//@request <Command> <JSON>`

Optional, decider files only. Says what a request for `<Command>` must carry; the
gateway refuses any other with `400`, before it is decided and before anything is
stored. A command no `//@request` names is not checked.

```
//@request BuyOffering {"id":"purchaseId","needs":["purchaseId","offeringId"]}
```

- `needs`: the fields it cannot be without. One that is absent, `null` or spelt
  another way is missing. Empty words are a value: the command's own rules refuse
  them, in their own words.
- `id`: the field holding the id of the stream it is sent to. When sent, it must
  be the `{id}` in the address; whether it may be left out is for `needs` to say.

The schema importer writes it from the command's fields: every one not marked
`optional` nor left out by a scenario that is accepted, and the first marked
`idAttribute`, which is what the [OpenAPI file](../schema.md) calls required. In a
program of your own, `h.DeclareCommands(doc)` does the same, for the commands that
carry an `aggregate` tag: one placed by `--aggregate` is not checked there.

It is no permission, so it holds for a **superuser** too. It is checked after
who may send the command, and after an `Idempotency-Key`'s saved answer, so what
was accepted stays accepted. It is for requests from outside: what a reactor, a
link or an in-process call out's answer sends goes through the registry and is
decided as it comes, since nobody is there to be refused. So is what a caller in
`--cqrsExternalCallerCollection` sends over HTTP. A caller of outside services
(`cmd/extcaller`) signed in any other way is checked like anyone else.

Malformed lines are refused at load, as `//@authorize`'s are.

## `//@transform <Type> <from> <to>`

Declares an upcaster for event `<Type>` from version `<from>` to `<to>`
(positive integers). The file must define
`transform_<Type>_<from>_to_<to>(data)`. Chains compose (`1→2`, `2→3`).
Applied at the store read path — see the
[versioning contract](../js-guide.md#deciders-tier-3).

---

## Row ops (projection return values)

`project(event)` may return: nothing (`undefined`/`null`), one op, or an
array of ops.

```js
{ upsert: { key: <keyval>, fields: { <field>: <value>, ... } } }
{ delete: <keyval> }
{ collection: "<declared collection>", ... }  // either op kind
```

- `collection` is optional with one declared schema, **required** with more
  than one; it must name a declared schema.
- `id`, `created`, `updated` and the key field may not appear in `fields`
  (ignored with a log).
- Upserts merge into the keyed row; deletes are no-ops when the row is
  absent. Ops apply in order.
