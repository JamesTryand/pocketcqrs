# Personal data

A field marked `pii` in an EventModeling document is **crypto-shredded**. Every value is
encrypted under the key of the data subject it belongs to before it reaches the append-only log.
Erasing the subject destroys that key, so every copy becomes unreadable: in the log, in read
models, in backups. The log itself is never edited.

The keys live in a key-management facade (a separate service, named by `KMS_FACADE_URL`). pocketcqrs only ever
asks it to encrypt, decrypt, hash and destroy, and a key never leaves it. This is the same design
dotnetcqrs uses, with the same wire format, so the two stacks agree on every stored value.

**Go target only, for now.** `schema import --lang go` generates all of this. `--lang js` refuses
a document with `pii` fields rather than writing them as plain columns. JS support is planned as
its own step.

## Declaring it

```json
{ "name": "customerId", "type": "string" },
{ "name": "email", "type": "string", "pii": true, "piiSubject": "customerId" }
```

`piiSubject` (schema 3.0.0) names the sibling field whose value is the subject's id. The importer
refuses anything it can't encrypt correctly:

- a `pii` field without `piiSubject`, or `piiSubject` without `pii`;
- a subject that isn't a sibling, is itself `pii`, or isn't text;
- a read-model column whose `pii` flag disagrees with the same field on the events that build it;
- `pii` on anything compared in SQL: a row key, a scope, a `dateRange` filter, or a derivation's
  key or amount;
- `pii` inside `subfields` (top-level fields only, for now).

A subject named like personal data (`email`, `phone`, ...) gets a warning. **Erasure is terminal:
a person who returns is a new subject with a new id.** Use an opaque id, never the email.

## What the generated code does

| Step | What happens |
|---|---|
| Command arrives at the gateway | A `$pii` object anywhere in the payload is a `400`: callers send plaintext, the platform encrypts. |
| Batching writer queues it | The command's pii fields are **sealed** (encrypted) before the row is written, so `commandqueue.db` never holds plaintext. |
| `Decide` | Sees plaintext when it reads a value: the shell decrypts on demand and runs `Decide` again, which is safe because it is pure. A value only copied forward is never decrypted. |
| Append | Fresh values are encrypted under their subject's key. A value can't be stored under a different subject than it was sealed for. Without the generated protector, the command fails rather than store plaintext. |
| Projection | Stores the `{"$pii":{"s":...,"c":...}}` envelope text as it is. |
| Read route | `GET /api/cqrs/rm/{collection}` (or `POST` with the terms in a JSON body) decrypts each page with one batch call per subject. |

Status codes: an erased subject is `410`; the key service being unavailable is `503` (retry);
a missing key is a `500` wiring fault.

## Reading it back

Each read model gets a generated route spec (`<collection>_query.go`) served by package
`queryroute`.

- **Who sees what** is the read model's own declaration (schema 3.8.0), the same rule as on
  the JS target. A caller with its `requiredRole` sees every row; superusers see everything. When
  it declares `selfAccess`, a person without the role sees **their own rows**, by the
  `SubjectOf` hook. That is the "show me my email" case, and it is valid: GDPR Art. 15 gives people
  the right to their own data. Its subject must be the subject of every pii column (the importer
  refuses otherwise). A granting scope (`grantsAccess`) admits the rows it selects for them too.
  **A read model holding personal data that declares none of these is superusers' only**:
  personal data is never readable by default, and self-access is no longer implied by the data.
- **Erased values** read `{"$redacted":true}`, distinct from `null`.
- **A pii column can't be filtered or sorted on** (`400`): it is ciphertext.
- **A query can be a POST.** `POST /api/cqrs/rm/{collection}` takes the GET's query terms as a
  JSON object body (`{"email":"a@b.example","perPage":20}`, each value a string, a number, true or false) and
  answers exactly what the GET does. **Send a search by a personal field this way**, so the term
  is never in a URL (access logs, proxies, browser history). `Config.RefusePersonalTermsInURL`
  (off by default) makes a GET searching a personal field a `400` naming POST; it will be turned
  on once callers have moved. See the [gateway reference](reference/gateway.md#read-models).
- **Registering the route locks the collection.** Its List and View rules are set to
  superuser-only, so PocketBase's own record API (list, view, realtime, expand) refuses everyone
  else. The route is the only read path.

## Watching it live

Locking the record API also takes away PocketBase realtime, so every generated route has a live
twin: `GET /api/cqrs/rm/{collection}/live`, server-sent events. Since v0.36.0 it also answers
`QUERY` with the terms in a JSON object body, so a search by a personal field can be followed
without its term in a URL; with `Config.RefusePersonalTermsInURL` a GET live route searching a
personal field is a `400` too, as the GET read route is.

- It sends `event: view` with the **same body** `GET /api/cqrs/rm/{collection}` returns for this
  viewer: the same access rules, the same reveals, the same query params. A caller the read route
  refuses is refused here too, before any stream.
- Then it sends another `view` whenever a committed write to the collection changes **this
  viewer's** result. The notice comes from PocketBase's after-commit record hooks, so the re-read
  sees the new rows; notices landing during a re-read coalesce into one more; an unchanged result
  is not pushed. Nothing polls.
- **Erasure pushes the redacted result.** It changes no row, so the reveal cache tells the route
  (`pii.Cache.OnErased`) when a subject is marked erased.
- It ends when the viewer disconnects, or with `event: expired` when their token expires: open it
  again with a fresh token. A failure while re-reading (the key service down) is `event: error`,
  and the stream stays open.
- Measured (200 personal-data rows, in-memory key service, this machine): a push costs about
  3 ms with a warm reveal cache and about 4 ms with a cold one. The query and the HTTP write
  are most of it. With a real key service, a cold page adds one round trip.
- `EventSource` can't send an `Authorization` header: read the stream with `fetch` (as dotnetcqrs
  hosts do), or put the session in a cookie the server reads.

## Searching it

A `match` filter (schema 3.1.0) makes a field searchable by a query param. Indexes live in
`search.db`, beside the other data files:

| Field | `exact` | `prefix` | `contains` |
|---|---|---|---|
| personal data | blind index: the facade's HMAC of the normalized value | HMAC of every prefix of `minPrefixLength`+ characters | normalized **plaintext** (warned at import) |
| plain | normalized value | normalized value | normalized value |

- **Normalization** follows schema 3.1.1's pinned rules byte for byte (package `match`), so a
  hashed index matches what dotnetcqrs writes.
- **Exclude `search.db` from backups.** It is rebuilt from the log, and its checkpoints live inside
  it, so a lost or unrestored file rebuilds from zero rather than staying partly empty.
- **Erasure.** A subject's rows are deleted when `SubjectErased` arrives, and again at startup from
  the facade's erasure ledger (`PurgeErased`). A value whose key is already destroyed is never
  indexed.
- **Key rotation** is noticed at startup. The index rebuilds at the new key version while searches
  stay on the old one, then switches over.
- **`prefix` over personal data** is only as private as access to the facade's `hmac` endpoint:
  anyone who can call it can confirm a guessed first few characters and extend the guess.
- **Limits.** A search matching more than 1000 rows is a `400`: narrow it.
- **Not with `rowKeyField`.** The index of a personal field is kept by stream, so a read model that names its rows by
  event fields is refused a search over personal data.

## Wiring a host

`schema import --lang go` prints the lines. In outline:

```go
piiDeps, err := pii.Wire(ctx, pii.WireOptions{Registry: registry, Engine: engine,
	Checkpoints: store, Loader: store, Writer: true}) // Writer false on a secondary
decider.RegisterProtected(registry, "order", order.Order(), order.NewProtector(piiDeps))

searchStore, err := searchindex.Open(filepath.Join(dataDir, "search.db"))
_, err = searchStore.PurgeErased(ctx, piiDeps.KMS)
idx, err := searchindex.Register(ctx, engine, searchStore, order.PendingShipmentsSearch, &piiDeps, indexKey)

readCfg := queryroute.Config{PII: &piiDeps, ResolveOwnRole: ownRole, SubjectOf: nil,
	Indexes: map[string]*searchindex.Index{"pendingShipments": idx}}
err = queryroute.Register(se, order.PendingShipmentsQuery, readCfg)
```

| Setting | Meaning |
|---|---|
| `KMS_FACADE_URL` | The facade's base URL. **Required:** `pii.Wire` refuses to start without it, and there is no in-memory fallback. |
| `KMS_INDEX_KEY` | The facade HMAC key this host's blind indexes use (one per host). |

`pii.Wire` registers the built-in `dataSubject` aggregate. It also runs the key destroyer on the
writer and a cache evictor on every node, seeded from the destroyer's position. Decrypted values
are cached per process, bounded and never persisted, so warm reads survive a key-service outage.

Give `pii.Wire` an `Outbox` (an `outbox.Open` of your own file) and the key service is called off
the engine's pass: the destroyer records each erasure there and `Wire` runs its worker, which
destroys the key and, when the facade fails, tries again later (1 s, 2 s, 4 s … at most an hour),
never giving up. The evictor then starts before the earliest erasure still waiting, so a key not yet
destroyed can't have its plaintext cached unseen. `Wire` runs that worker on the context it is
given, so hand it one that lives as long as the host.

## Erasing someone

```
POST /api/cqrs/dataSubject/{subjectId}/EraseSubject
```

The command appends `SubjectErased` and is idempotent. The key destroyer then destroys the key,
caches drop the subject, and the search indexes delete their rows. From then on, reads return
`{"$redacted":true}` and new personal data for that id is refused with `410`. **Erasure has a
bounded lag** (it is a projection of the event), not instant effect.

**Erasure is closed until you decide who may do it.** With no `Authorize` hook on the gateway,
every command is allowed, so the gateway refuses every `dataSubject` command with `403` and records
nothing. Wire `gateway.Config.Authorize` with a policy saying who may erase whom (an administrator
role, say). Once a hook is wired, `dataSubject` commands go through it like any other command.

**Who may ask can be declared in the document.** `dataSubjects.erasure` (schema 3.2.0) says who may
send `RequestErasure`: `self: true` for a caller's own subject id, `roles` for any subject's, and
with `via` the subject ids a read model says the caller owns (a person who came back after an
erasure has a new subject id):

```json
"dataSubjects": { "erasure": { "self": true, "roles": ["support"] } }
```

`authorize.BuildErasureRequest(doc)` reads it into `Authorizer.ErasureRequest`. The `Authorizer` is
the one place "no policy allows it" does not hold: **every `dataSubject` command is refused unless
the declaration admits it, and it only ever admits `RequestErasure`** (schema 3.7.1). Without the
declaration, no one may ask, so wiring an `Authorizer` can't open erasure by accident. Holding,
approving, legal holds and erasing directly are never a document's to declare: a host that allows
them decides so in its own `Config.Authorize`, before handing the rest to the `Authorizer`:

```go
rule, err := authorize.BuildErasureRequest(doc)
az := &authorize.Authorizer{Policies: policies, ErasureRequest: rule,
	ResolveOwnRole: who.Role, ResolveOwnSubjectID: who.Subject} // who: caller.Names{...}, the fields your flags name
cfg.Authorize = func(re *core.RequestEvent, aggregate, command, id string, payload []byte) (bool, error) {
	if strings.EqualFold(aggregate, pii.SubjectAggregate) && command != pii.RequestErasureCommand {
		return isAdministrator(re.Auth), nil // your own rule
	}
	return az.Authorize(re.App, aggregate, command, id, payload, re.Auth)
}
```

**On `host.Run` (v0.19.0) there is nothing to hand-wire.** In your program's `Register` hook,
`h.DeclareCommands(doc)` enforces the document's command permissions and its
`dataSubjects.erasure`, and `h.AuthorizeSubjectCommand` is your own rule for the rest:

```go
deps, err := h.WirePII() // pii.Wire on the platform's registry and engine; needs KMS_FACADE_URL
if err := h.DeclareCommands(doc); err != nil { return err }
h.AuthorizeSubjectCommand = func(re *core.RequestEvent, command, id string, payload []byte) (bool, error) {
	return h.OwnRole(re.Auth) == "operator", nil // your own rule
}
```

See [go-guide.md, "Your own program"](go-guide.md#your-own-program).

## Requests, and governing them

Besides `EraseSubject`, the core `dataSubject` aggregate has one more command: `RequestErasure`
records `ErasureRequested` (`requestedBy`, `reason`, `requestedAt`). A request records that someone
asked; it erases nothing. Asking twice is harmless; asking after erasure does nothing. A reason is a
short code (`asked-by-subject`, `legal-hold`), stored in the clear and kept after the erasure, so
never personal data; over 200 characters is refused. `pii.AcceptedCommands(state)` says which
commands a subject would act on, for a screen.

With only `pii`, nothing acts on a request: deciding one is the host's. Erasure is permanent, and a
business is usually obliged to keep some records about a person for a time (GDPR Article 17(3)
exempts what the law requires kept), so pocketcqrs ships an opt-in module that governs requests:
package `retention`, the same lifecycle as dotnetcqrs's, with the same command and event names.

### Package retention

```
 (none) --RequestErasure--> Requested --policy: not yet--> Held --review--> (asked again)
                               |  policy: go                                   |
                               v                                               |
                            Approved --EraseSubject--> Erased (terminal)  <----+
 a legal hold (PlaceLegalHold / ReleaseLegalHold) blocks approval and erasure at any stage
```

| Command | Event | Sent by |
|---|---|---|
| `RequestErasure` | `ErasureRequested` | whoever your hook lets ask |
| `HoldErasure` | `ErasureHeld` (reason, review date) | the governor, or an administrator |
| `ApproveErasure` | `ErasureApproved` | the governor, or an administrator |
| `PlaceLegalHold` / `ReleaseLegalHold` | `LegalHoldPlaced` / `LegalHoldReleased` | an administrator |
| `EraseSubject` | `SubjectErased` | the governor; an administrator as a direct override |

The module only adds refusals to the core: `EraseSubject` is refused under a legal hold.
`retention.AcceptedCommands(state)` covers all six commands.

Whether a request may proceed is the business's call: a `retention.Policy`.
`retention.PeriodPolicy{Years: 6, Activity: a, Reason: "statutory-records"}` holds a request until
six years after the subject's last activity (`SubjectActivity` is yours to implement);
`CompositePolicy` holds while any duty holds, until the latest date; `AllowAll` is for a system with
nothing to retain.

```go
gov, err := retention.Wire(ctx, retention.WireOptions{
	Registry: registry, Engine: engine, Loader: store, Policy: policy, Outbox: box, Logger: logger,
})
```

Call it on the writer, before or after `pii.Wire`: either way the governed decider is the one
registered. The `Governor` asks the policy on each request (and when a legal hold is released), then
approves or holds; it sends `EraseSubject` once approved, and the key destroyer does the rest. A hold
with a review date is a review recorded in the outbox, due on that date, so a held request is looked
at again exactly then (no timer loop). Everything the governor sends is attributed to
`system:retention-policy`.

Who may send which command is yours to declare: your `Authorize` hook must cover every command in
`retention.Commands`. Typically a wider group may ask than may hold, approve, place or release a legal
hold, or erase directly.

For an administrator screen, build a read model like any other. `examples/erasurequeue` is one you
can copy: a projection of the `dataSubject` events into a superusers-only collection.

Erasure is whole-subject: it makes every value under the subject's key unreadable.
