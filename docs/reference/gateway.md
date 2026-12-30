# Gateway (HTTP) reference

PocketCQRS adds five route groups to the stock PocketBase API (which serves
queries unchanged — see any PocketBase docs for `/api/collections/...`).

## Commands

```
POST /api/cqrs/{aggregate}/{id}/{command}
```

Body: the command payload as JSON (may be empty; defaults to `{}`).

**Auth**: a PocketBase record or superuser token is required unless
`--cqrsAllowAnonymous`, in `Authorization`, with or without `Bearer `; or a sign-in server's access token, where the
deployment names one ([Signed in elsewhere](cli.md#signed-in-elsewhere-passed-on-by-a-frontend)). The authenticated record is stamped into every
resulting event's metadata:

```json
{ "actor": "<the caller's id>", "actorCollection": "<collection>", "now": "<UTC ts>" }
```

The caller's id is the record's own, or what its [`--cqrsSubjectField`](cli.md) holds; with that flag, a caller
whose record has none is `<collection>:<record id>`. One that begins `reactor:`,
`extcall:` or `system:`, as the system's own names do, is refused with `403` and nothing is recorded.

**Who may send it**: the stock server checks the command's
[`//@authorize`](directives.md#authorize-command-policy-json) policy, if its
decider declares one (the schema importer writes it from the model's
`requiredRole`, `fieldGatedRole`, `requiredOwnership.via` and `scope`). A
caller it refuses gets `403`. A command with no policy is allowed to every
caller admitted above, and a superuser passes every policy. A Go host sets
`gateway.Config.Authorize` itself instead.

**The HTTP shape is the command gateway contract v0.1** (frozen 2026-11-21,
the same for pocketcqrs and dotnetcqrs; `gateway/contract_test.go` is the
conformance probe). In short:

**Responses**:

| status | when | the caller |
| --- | --- | --- |
| `200` | decided: `{ "events": [...] }`, the appended envelopes, each with `type`, `aggregate`, `aggregateId`, `data` and `metadata` as JSON objects. No events is `"events": []`, never `null` | done |
| `400` | refused by the decider (its message, verbatim, in `detail`) — **only** an error the decider's `decide` itself returned or threw — or a malformed command: a `"$pii"` object in the body, an `Idempotency-Key` over 200 characters, or a request [its document does not describe](directives.md#request-command-json) (a field it needs is missing, or it names another id than the one in the address) | final: the same request gets the same answer until the stream changes |
| `401` | no credential, or one that does not verify | final |
| `403` | the caller may not send it: a configured `Authorize` hook refused it (the refusing declaration's own message when it names one, a command `scope`'s `message`), an ownership rule in the decider, or an erasure command with no policy wired | final |
| `404` | unknown aggregate | final |
| `409` | lost the race for the stream (it changed between load and append); nothing applied | retry: a new decision, even under the same key |
| `410` | the data subject was erased | final |
| `422` | the `Idempotency-Key` was already used for a *different* request — see below | final |
| `503` | not taken, nothing applied: maintenance mode (retry after `system maintenance off`), the event store stayed locked past its busy timeout, the key service is unavailable, the stream could not be loaded (read or upcast), the system mode, the `Authorize` hook or the idempotency record could not be read, the command queue is full, or this node is a read-only secondary with no `--cqrsMasterAddr`. Always with `Retry-After` (seconds) | retry, honouring `Retry-After` |
| `500` | the platform failed after loading: folding the stream (`evolve`), the append, a JS `decide` that hit the execution timeout or returned something that is not an event list | it may or may not have applied: retry with the same key |
| `504` | command batching is on and the command's batch did not commit within `--cqrsBatchTimeout`; the log says what then became of it | as `500` |

**Every answer but a `200` that the gateway makes is an RFC 9457 problem body**,
with `Content-Type: application/problem+json` (PocketBase's own middleware, which
runs first, keeps its shape: a body over its size limit, its rate limiter):

```json
{ "status": 400, "title": "Bad Request", "detail": "entitlement does not exist", "reason": "does-not-exist" }
```

- `detail` is the decider's message exactly as it returned or threw it: not
  re-cased, not punctuated.
- `reason`, on a refusal, is the machine-readable part. The two refusals the
  generators write always carry it: `does-not-exist` (`<aggregate in words>
  does not exist`: the stream the command needs is not there yet) and
  `already-exists` (`<aggregate in words> already exists`: a create sent to a
  stream that exists). A Go decider can give any refusal its own reason with
  `decider.Refuse(reason, message)`. **Decide on `reason`, never on the words
  in `detail`.**
- `hint` (and `depth` on a full queue) are extra members some answers carry.

### Idempotency

**Send an `Idempotency-Key` header** (at most 200 characters). A retry carrying
the same key *and* the same aggregate/id/command/body replays the first `200`
verbatim — the same events — instead of re-deciding the command. Nothing else
is replayed: a `409` applied nothing, so the retry is decided again, and a
`400`, `401`, `403`, `404`, `410` or `503` is never recorded. The same key with a
*different* request is a `422` rather than being silently replayed or silently
applied twice. Two requests under one key at the same moment are answered one
after the other, so the second meets the same rules.

**The log answers when the saved answer was lost.** Every event a keyed request
appends carries, in its `metadata`, `idempotencyId`: a hash of the key and the
request (never the key itself), written in the append's own transaction. If the
node died between the append and saving the answer, or the save failed, the
retry finds those events and gets the first `200` verbatim all the same. A
request that appended nothing leaves nothing to find and is decided again. One
still in the queue when it is sent again (after a `504`) is applied once, and
both get its answer.
Saved answers are pruned after 7 days; an answer found in the log is not.

Generate the key **client-side**. Only a caller that generates its own key can
send the same one when it retries, which is the entire mechanism; a
server-minted key would differ on every attempt and deduplicate nothing.

Requests without the header are unaffected, and **that is the case to
understand**: without a key there is no idempotency here at all.

> **A decider is not a substitute, and this document used to say it was.**
> A decider that happens to reject an already-applied intent ("task already
> exists") does make *that* command safe to retry — but it is a property of the
> domain, not of the platform. `AddOrderLine` twice is legitimately two lines,
> and no decider can tell a retry from a genuine second intent, because nothing
> on the wire distinguishes them. Without a key, a client that retries after an
> ambiguous timeout can double-apply.

Records live in their own `idempotency.db` and are kept **at least 7 days** (a
payment processor redelivers for days): `--cqrsIdempotencyRetention`, default
`168h`, after which the hourly pruner deletes them.

**Reactions carry this too.** A reaction is a command, and it is stamped with a
`commandId` derived from its cause — the reactor's name, the causing event's id
and the reaction's index — so an at-least-once redelivery of the same event is
recognised and skipped rather than relying on the target having a uniqueness
rule of its own.

## Read models

```
GET  /api/cqrs/rm/{collection}?name=al&perPage=20
POST  /api/cqrs/rm/{collection}        {"email":"a@b.example","perPage":20}
QUERY /api/cqrs/rm/{collection}        {"email":"a@b.example","perPage":20}
GET   /api/cqrs/rm/{collection}/live?...
QUERY /api/cqrs/rm/{collection}/live   {"email":"a@b.example"}
```

Since v0.36.0 each also answers the HTTP **QUERY** method (the IETF httpbis draft: safe and idempotent, its terms
in the body): `QUERY` on the read route answers exactly as the POST does, and `QUERY` on the live route opens the
same stream as the GET, its terms taken once from a JSON object body. So a search by a personal field can be
followed without its term ever being in a URL.

A read model's generated route (package `queryroute`; Go target). The GET takes
its terms in the query string: a plain column's value as a filter, a `match`
filter's search, `page`, `perPage` (at most 500) and `sort` (`-` for
descending). The POST takes **the same terms as a JSON object body**, each value
a string, a number, `true` or `false`, one per term (a list is a `400`), at most 64 KiB (`413`
over it); an empty body is no terms. It answers exactly what the GET answers:
the same access rules, self-access, paging, reveals, errors and body. A body
that is not a JSON object is a `400`.

**Send a search by a personal field (an email, an address) as POST**, so the
term is never in a URL, where access logs, proxies and browser history keep
it; to follow such a search, `QUERY` its live route (v0.36.0). A GET doing so works for now, while callers move; the host option
`queryroute.Config.RefusePersonalTermsInURL` (off by default) answers it `400`,
naming POST, and will be turned on once callers have moved (decided
2026-11-21). A generated host builds `queryroute.Config` in generated code, so
a deployment turns it on without code: set the environment variable
`CQRS_REFUSE_PERSONAL_TERMS_IN_URL=1` (or `true`) and every read model the node
serves refuses it (dotnetcqrs reads `Cqrs:RefusePersonalTermsInUrl` from
configuration the same way). Unset, or any other value, leaves the host's own
setting. The live route (server-sent events, see
[personal data](../personal-data.md#watching-it-live)) refuses it too, since v0.36.0.

**A term is read as its column holds it** (v0.50.0): `true` or `false` (or `1`, `0`) for a yes or no, a number for a number, and
for a date either a day, `2026-12-28`, which finds all of that day in UTC, or a moment, `2026-12-28T09:30:00Z` or as a row shows it. Nothing at all
finds the rows with no date. Anything else is a `400` naming the term.

Auth: a token is required (`401` without one); who sees which rows is the read
model's declaration, described in [personal data](../personal-data.md#reading-it-back).

## HTTP functions

```
GET|POST /api/fn/{name}
```

Runs the `handle(request)` of `pb_functions/<name>.js`. Same auth rules as
commands. The function shapes its own response: returning
`{status, body, headers}` is honored as-is; anything else is a `200` JSON
body. Function errors return `500` with the error message (also logged).

## Admin

```
POST /api/cqrs/admin/reload
```

**Auth**: superuser token required (`401` otherwise).

Hot-reloads the functions directory. Everything compiles/validates before
any live structure is touched — a broken file aborts with `400` and the
previous code keeps serving.

- **Any mode**: effect (event), HTTP and cron functions are swapped;
  durable checkpoints carry by name.
- **Maintenance only** (`system maintenance on`): JS projection schemas are
  reconciled (additive), JS projection consumers are swapped, and JS
  deciders are re-validated then swapped — a decider that fails validation
  keeps its previous code; removed files unregister (404); built-in Go
  aggregates can never be displaced. The store's upcaster is rebuilt from
  the validated decider set.

**Response** `200`:

```json
{
  "mode": "maintenance",
  "effectsReloaded": ["fn:task_audit.js"],
  "httpReloaded": ["hello"],
  "cronReloaded": ["heartbeat.js"],
  "schemaTier": "reloaded",
  "projectionsReloaded": ["notes"],
  "decidersReloaded": ["note"],
  "decidersRemoved": [],
  "decidersRefused": []
}
```

(`schemaTier` is `"skipped: not in maintenance"` when running; the
`*Removed`/`*Refused` fields appear only when non-empty.)

### Function files

```
GET    /api/cqrs/admin/functions                    list the functions directory
GET    /api/cqrs/admin/functions/{name}             read one file's source
GET    /api/cqrs/admin/functions/{name}/previous    the copy kept by the last overwrite
PUT    /api/cqrs/admin/functions/{name}             write it   body: {"source": "..."}
DELETE /api/cqrs/admin/functions/{name}             remove it
```

**Auth**: superuser token required (`401` otherwise).

**Trust model — stated plainly**: these routes write code that the server
executes in-process (goja). That is deliberate and it is not a new exposure:
functions are trusted, owner-authored code by design, `pack import` already
writes the same files, and a superuser can already reload them. Untrusted
function code remains the open question a wasm runtime would answer. Treat
anything holding a superuser token as an administrative surface.

`{name}` must be a single `.js` file name — letters, digits, dot, dash and
underscore, starting with a letter or digit. Anything else is a `400`:
separators, `..`, absolute paths and Windows device names (`CON.js`) are all
refused, and the resolved path is re-checked to be a direct child of the
functions directory.

The listing reports what each file declares, as the loader reads it:

```json
{
  "dir": "pb_functions",
  "files": [
    {"name": "task_audit.js", "size": 412, "modified": "2026-08-04 09:00:00.000Z",
     "declaration": {"kind": "effect", "eventTypes": ["TaskCreated"], "schemaBearing": false}},
    {"name": "notes.js", "size": 690, "modified": "2026-08-04 09:01:00.000Z",
     "declaration": {"kind": "projection", "projection": "notes",
                     "collections": ["notes"], "schemaBearing": true}}
  ]
}
```

`kind` is `effect` (event/http/cron), `projection`, `decider`, or `none` for a
file with no directives — which the loader ignores, and a reload drops.
`schemaBearing` is what decides whether activation needs the maintenance
barrier. A file that does not parse is listed **with its `error`** rather than
omitted: it is the file that blocks every reload, so it is exactly the one
worth finding.

**A write is refused unless the source loads** (`400` with the parse or
compile error). Reloads are all-or-nothing, so an unloadable file in the
directory would abort every later reload — including the one that fixes it.

**Saving is not activating.** `PUT` and `DELETE` answer with
`"active": false` and a hint: nothing is live until
`POST /api/cqrs/admin/reload`, and a schema-bearing file needs maintenance
mode first. A deleted file keeps serving until that reload drops it.

**Overwriting keeps one copy.** A `PUT` over an existing file first copies it
to `<name>.js.prev` and reports `"hasPrevious": true`; `GET .../previous`
returns that source. It is not history — one version, overwritten by the next
save — but the functions directory of a deployment is usually not
version-controlled, and without it a mis-paste through the editor is
unrecoverable. `.prev` files are not `.js`, so the loader ignores them and the
listing does not show them.

### Dry run

```
POST /api/cqrs/admin/dryrun
body: {"name": "note.js", "source": "...", "mode": "decider",
       "streamId": "n1", "command": "CreateNote", "payload": {}, "diff": false}
```

Runs candidate source against real history **without appending events or
touching collections** — the HTTP face of the [`dryrun` CLI](cli.md#dryrun),
and the check to run before saving. The candidate is compiled into a scratch
runtime, never the live one.

`mode` is required and explicit — the caller knows the file's kind from the
listing, and a server-side guess would fail by silently running the wrong
check:

| mode | what it does |
| --- | --- |
| `compile` | parses and compiles only — the whole check for effect/http/cron functions |
| `decider` | applies the same gate a reload does — contract probe plus `//@handles` coverage — then folds existing streams (`streamId` limits it to one, and returns its final state). Passing means a reload would accept the decider, which folding alone would not tell you for an aggregate with no history yet |
| `decide` | reports the events a command **would** produce on a real stream, or the refusal if the decider rejects it; needs `streamId` and `command` |
| `reactor` | replays matching history through `reactTo(event)` and reports the commands it **would** dispatch, without a registry installed — nothing can be dispatched even by accident |
| `projection` | simulates the projection over the log in memory; `diff: true` also compares against the live collections |

Every mode answers `200` with `ok`, a `summary` sentence and its mode-specific
fields; a candidate that fails to load or fold is a `400` carrying the error.
`projection` also reports `ignoredValues` — values `project()` returned that
are **not** row ops and would be discarded at runtime, which is what turns a
mysterious empty collection into a named mistake. `reactor` reports the same
kind of count under `ignoredValues` for return values that are not
recognisable dispatch descriptors.
`decider` and `projection` report `events` as the **count** of history they
folded; `decide` reports the events it would append under **`produced`** — a
separate field, because one name meaning two shapes by mode is a trap for
every client.

**A refused `decide` is still a `200`** — the status reports whether the
simulation ran, not the verdict it reached, so a working decider saying "no"
is distinguishable from a broken one (the dead-letter retry convention,
applied here too). Clients branch on `rejected`, never on the HTTP status:

```json
// rejected
{"mode": "decide", "ok": false, "rejected": true,
 "message": "note already exists", "summary": "..."}

// accepted
{"mode": "decide", "ok": true, "rejected": false,
 "produced": [{"type": "NoteCreated", "data": {...}}], "summary": "..."}
```

`reactor` reports `{ok: true, reactor, events, dispatches, ignoredValues,
summary}` — `events` is the count of matching history replayed, `dispatches`
the descriptors it would send (nothing is actually dispatched; no decider
runs).
The `diff` caveat from the CLI applies here too: read-modify-write projections
read live state during simulation, so only absolute-recompute projections are
expected to come back clean.

### Catalog

```
GET /api/cqrs/catalog
```

**Auth**: superuser token required (`401` otherwise).

Returns the platform catalog as JSON — the same document the
[`catalog` CLI](cli.md#catalog) renders as Markdown: aggregates, empirical
event types, consumers with checkpoints, guarded collections, functions and
reactor flows, plus mode and log totals.

`totals` carries `events`, `maxPosition`, `streams` and
`deadLettersPending`. Measure consumer lag against **`maxPosition`**, not
`events`: checkpoints record a position, and positions are `AUTOINCREMENT`,
so an event count is not interchangeable with the head of the log.

The `mermaid` field carries the platform flowchart as Mermaid source (the
same rendering the CLI embeds in Markdown), so consumers can show the
diagram without reimplementing the renderer.

```
GET /api/cqrs/catalog/live
```

Since v0.37.0, the same catalog as server-sent events: `event: catalog` with
the document at once, then again whenever the engine's progress changes (a
consumer's checkpoint moves as it applies an append, or it blocks). An
unchanged catalog is not sent again, and nothing is sent on a timer. Same
auth as the catalog. The ops dashboard's live panels follow it instead of
reading the catalog every 2 seconds. In Go, `consumers.Engine.WatchProgress`
is the notice underneath.

## Operations

The operational API is the platform's public log interface — dashboards and
out-of-process read-model consumers tail the log through it instead of
touching `events.db` (preserving the single-process model). All routes
require a superuser token (`401` otherwise); all reads see events at their
latest schema version (store-level upcasting).

```
GET /api/cqrs/events?after=&before=&limit=&aggregate=&aggregateId=&type=
```

The log feed, always returned in ascending global position order. `limit`
defaults to 100 and caps at 1000. Response: `{ "events": [...] }`.

Filters: `aggregate` and `type`; `aggregateId` narrows to a single stream
(pair it with `aggregate` — stream identity is aggregate + id).

Bounds: `after` is exclusive (0 = from the start), `before` is exclusive
(0 = no upper bound). Page **forward** with `after` = the last seen position;
page **backward** with `before` = the first seen position.

`before` is not sugar for `after − limit`: under a filter the matching
positions are sparse, so the previous page cannot be computed by
subtraction. When `before` is set the batch is taken from the `before` end
of the range, so if both bounds are given, `after` acts as a floor guard
rather than the start of the window.

The catalog's `totals.maxPosition` is the companion to this feed: it is the
head of the log, so `maxPosition − checkpoint` is how far a consumer is
behind. See [Catalog](#catalog) above.

```
GET /api/cqrs/streams?aggregate=
```

One row per stream: `{ "streams": [{ aggregate, aggregateId, events,
lastPosition, updated }] }`, ordered by aggregate and stream id.

```
GET /api/cqrs/deadletters?all=
```

Failed function deliveries, and reactions kept after the engine's retries
(v0.41.0): `{ "deadLetters": [...] }` — pending only unless `all=1`.

```
POST /api/cqrs/deadletters/{id}/retry
POST /api/cqrs/deadletters/retry             (every pending dead letter)
POST /api/cqrs/deadletters/{id}/dismiss
```

`retry` re-delivers the captured event envelope through the **current**
code (an effect function's through the function, a reactor's through the
reactor) — fix the cause, then retry. It answers
`200` with

```json
{ "id": 3, "consumer": "fn:audit", "resolved": false, "attempts": 4, "error": "..." }
```

A retry that fails again is **not** an HTTP error: a poison event staying
poison is the ordinary case, and a caller has to tell it apart from a broken
endpoint. Successes set `resolved: true`; failures record another attempt and
return the new failure text. `4xx` is reserved for a malformed or unknown id.
The bulk form answers `{ "results": [...] }` with one entry per pending
letter, oldest first.

`dismiss` resolves a dead letter without re-delivering it (`404` for an
unknown id). Both routes adjudicate exactly like the
[`deadletter` CLI](cli.md#deadletter) — they share one implementation.

```
GET  /api/cqrs/admin/mode
POST /api/cqrs/admin/mode   { "mode": "running" | "maintenance" }
```

Reads or sets the system mode barrier. `POST` validates like
`store.SetMode`: an invalid mode is a `400` and the current mode is
unchanged. While `maintenance`, domain commands are rejected (`503`) and
schema-bearing functions may be reloaded.

### Scaffold

```
POST /api/cqrs/admin/scaffold
body: {"aggregate": "ticket",
       "commands": [{"name": "OpenTicket", "once": true,
                     "fields": [{"name": "subject", "type": "text"}],
                     "events": [{"name": "TicketOpened",
                                 "fields": [{"name": "subject", "type": "text"}]}]}],
       "readModels": [{"collection": "tickets", "key": "ticketId",
                        "fields": [{"name": "subject", "type": "text"}]}]}
```

Generates a JS decider and (when a read model is described) a JS projection
from a description of a slice. It **writes nothing**: the files come back as
`{files: [{name, source, kind}], hint}` and are saved through
`PUT /api/cqrs/admin/functions/{name}` like anything else, so generated code
goes through the same load check, the same dry run and the same maintenance
barrier. Generated code gets no shortcut.

An invalid model is a `400` listing **every** problem at once, not the first —
the description is written by a person or an importer, and fixing one issue at
a time is a poor way to spend either's attention.

A command's `events` is a list, not a single name — it records **what can
result**, not how the result is chosen: `[TicketOpened]` for the ordinary
case, `[PaymentAccepted, PaymentRefused]` when a command may resolve one of
several ways. The generator emits the first event as a runnable default and
a warning names any command whose outcome rule still needs writing —
choosing between them is business logic, and it lives in `decide()`.

Marking a command `once` makes it the slice's create: the generated decider
refuses it on a stream that already exists, and `requiresExisting` refuses a
command on a stream that does not. An event marked `endsStream` (a removal)
resets "exists", and **the end is final**: a `once` command refuses a stream
that has ended (`<aggregate> has ended and cannot begin again`), so a deleted
entry's id can never be used again. Mark the command `canBeginAgain` when an
end is not final (an assign after an unassign); the importer sets it when one
of the slice's scenarios does exactly that. Everything past that — the invariants that
make this domain rather than any other — is the author's, which is why the
output is meant to be read and edited rather than shipped.

The generator is deliberately driven by an intermediate model rather than by
the form that first needed it: the dashboard's wizard and (later) the
eventmodelschema importer are two front-ends onto the same generator.

## Write-guard (all collections API routes)

`POST/PATCH/DELETE /api/collections/<guarded>/records` on any
projection-owned collection returns `403` for everyone, superusers
included:

> Direct writes to '\<collection\>' are disabled; state changes must go
> through the command API (POST /api/cqrs/{aggregate}/{id}/{command}).

The only writers are projections (server-side, via an internal marker that
never crosses the HTTP boundary).
