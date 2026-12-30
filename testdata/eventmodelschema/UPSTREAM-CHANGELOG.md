# Changelog

Tracks `eventModelingSchemaVersion` releases of `schema/eventmodeling.schema.json`.
See `docs/design-notes.md` for the full rationale behind each change.

## 6.10.0 — a shared row says why, and a scenario says cleared or left out

Additive: every 6.9.x document is a 6.10.0 document.

- **A read model whose rows leave out an event's own id says why,** in `rowsSharedBecause`. Two records carrying the same value write one row,
  which is right for an entry carried into the next year and a fault otherwise. A generator refuses one that says nothing, in a document of
  6.10.0 or later; an earlier document gets a warning.
- **A scenario's `then` may say how a field is unset:** `"unset": {"left": "cleared"}` when the event names it as null, `"leftOut"` when it does not
  mention it. On an automation's commands too. A null in `data` still means either.
- Said, not changed: the order of a document's slices means nothing.
- Examples, in `schema/examples/`: `left-out.json`, `repeated-outcomes.json`, `chained-automations.json`.

## 6.9.0 — what an event leaves out stays as it was

Every 6.8.x document is a 6.9.0 document. No shape changes: this says what was never said, so two generators can no longer differ.

- **A field an event leaves out stays as it was,** in the aggregate's state and in every read model. **A field it names as null is
  cleared.** Clearing is always said, never assumed.
- **A command field left out is left out of the event;** one the command names as null is null on the event. An outcome's copy of a
  command field follows that field. A copy of a state field with no value leaves the event field out. A count always gives it.
- Example: `schema/examples/left-out.json`.

## 6.8.0 — a number counted up or down

Additive: every 6.7.x document is a 6.8.0 document.

- **An outcome's `set` may count:** `{"state": name, "plus": n}` puts so many more than the state keeps on the event, and
  `{"state": name, "minus": n}` so many fewer. `n` is a whole number of at least 1, written in the document. Both fields are
  `integer` or `long`; JSON Schema can't look a field up, so a generator refuses any other.
- **A state field no event has set counts as 0 there,** and only there. A plain copy still leaves the event field unset, and a
  condition still reads it as unset.
- Example: `schema/examples/counting.json`.

## 6.7.1 — a row is named by text

Words only: no document that validates stops validating.

- **`readModel.rowKeyField` names text** (`string` or `uuid`), alone or with others. The words let a number be "written plainly", which two
  languages can do differently, so one thing could get two rows. JSON Schema can't resolve the field's type: a generator refuses any other.

## 6.7.0 — a row named by several fields

Additive: every 6.6.x document is a 6.7.0 document.

- **`readModel.rowKeyField` may list several fields** that name a row together, such as a member and a book. The row's
  `idAttribute` field holds their values joined, as a coordinating document joins a target id (`%` written `%25`, `:` written
  `%3A`, joined by `:` in the order listed). One field means what it did.
- Example: `schema/examples/several-key-fields.json`.

## 6.6.0 — a stream continued by another, its state brought forward

Additive: every 6.5.x document is a 6.6.0 document.

- **`continues` on an event:** it opens its stream as the continuation of another of the same aggregate (a new year of an
  account, say). It names the event's field holding that stream's id, for good.
- **`carriesTo` on an event:** it closes its stream and brings its state forward into the one that continues it, which
  starts from that state from then on. The closed stream refuses every command.
- **`stream` on a scenario's given event:** the stream it was recorded on, when that is not the command's own.
- Example: `schema/examples/brought-forward.json`.

## 6.5.0 — questions, notes that record a decision, and a command for every matching row; coordinating document 0.5.0: notes

Additive: every 6.4.x document is a 6.5.0 document, and every 0.4.0 coordinating document a 0.5.0 one.

- **`questions`** (a registry): a message not worked out yet, with a `name`, a free `note`, and the events it comes
  `after`. An automation's `triggerEventIds` and a read model's `builtFromEventIds` may name it where they would name an
  event. A generator leaves out each step an open question starts and names it; a release with an open question is
  refused. Answered, it names the events that took its place (`replacedBy`), and nothing may name it any more.
- **A hotspot records a decision:** `decided` (the date) and `settles` (the kinds of finding it answers about its target).
- **A hotspot may be pinned to more:** a field, a scenario, a refusal, an expected event, or a question.
- **`forEach` on an automation:** the command is sent once for every row of a read model whose fields equal the trigger
  event's (`match`, equality only). `targetIdField` then names a field of the row, and each command field comes from the row
  or else the event. The rows are those standing just before the event, made from the read model's own events: the read
  model itself is never read.
- **A scenario of kind `automation`:** the events given, the last being the trigger, and every command sent (`then.commands`,
  in any order; an empty list says none). Any automation may have one. Example: `schema/examples/for-each-row.json`.
- `manifest.schema.json`, `split.js` and `join.js` carry `questions`.
- **`architecture.schema.json` 0.5.0:** `hotspots`, each on a system, an edge or a flow. `architecture-check.js` refuses
  one pinned to something the document does not have.
- Example: `schema/examples/notes-and-questions.json`.

- `schema/README.md` gives the coordinating document's version as 0.4.0 (it said 0.3.0; 6.4.2 was tagged with it).
  The root README's 4.2.0 history line says 0.1.0 again, as it was then (an earlier fix here wrongly changed it).

- **`newId` on a command's field:** the id of something the command makes, so nobody is asked for it.
- **`is: webName` and `is: notWebName`** in a condition (`refuseWhen`, an outcome's `when`): whether a text can be one part
  of a web address. It can when it has 1 to 63 characters, only `a` to `z`, `0` to `9` and `-`, and neither starts nor ends
  with `-`. A field that is not set is neither. The field is text, and never personal data. Example:
  `schema/examples/web-name.json`, whose scenarios are the rule's whole edge.

## 6.4.2 — coordinating document 0.4.0: a link carries the sender's stream position; a target id may join several fields

The EventModel schema is unchanged at 6.4.1; `architecture.schema.json` goes to 0.4.0. Additive: every 0.3.1 document
is a 0.4.0 document, and an edge that uses neither addition translates exactly as before.

- **`edgeMessage.sequence`:** the source event's position in its own stream (its aggregate instance's, 1 for the
  first; never the store's). A receiver can then tell a sender's newer statement from an older or repeated one, which
  a carrier's order cannot promise. A sender on an older runtime leaves it out; a receiver whose edge needs it keeps
  such a message as a dead letter, never sending the command without it.
- **`edge.derived`:** command fields (keys) that take a value the edge makes rather than a field of the event:
  `"sequence"` (an integer field) or `"targetId"` (a string field: the target id, for a command that keeps the id
  it is sent to). A field is mapped or derived, never both, and a derived field counts as mapped for the required
  fields check.
- **A target id of several fields is translated.** Each value is written as one field's is (a string as it is, a
  number plainly), with `%` written `%25` and `:` written `%3A`, and the values are joined by `:` in the order
  `targetId` lists them, so two different sets of values never make one id. A value missing or empty in any of them
  leaves no target. One field is unchanged: its value, unescaped.
- **`edgeExample.sequence`:** the position an example's source event has, given exactly when its edge derives one.
- `architecture-check.js` checks all of it (`fields`, `examples`; two views of one link must derive the same
  fields), and its test has two variants that must pass and ten breaks that must be refused.
- **order-fulfillment's place-order scenario (both layouts) names no `orderId`.** Its command carries none and the
  scenario gives no stream, so no generated code can write the one it named: a scenario says only what can be
  generated (6.4.1). Found by dotnetcqrs 0.56.0's verify, which now compares a command scenario's event data with what
  the generated code writes, as pocketcqrs v0.38.0's does (pocketcqrs cannot apply this example: it declares
  partitioning).

Why: a backend's statement of a plan's use is kept on a stream per plan, dimension and month, and newer statements
replace older ones. The sender's model can make neither the ordering number nor the one id; a hand-written hook in each
backend could, at the cost of more hand code (the hub's QUESTIONS GI1; the user chose the framework, 2026-12-22).

## 6.4.1 — a scenario says unset with null; three examples say only what can be generated

No structural change: every 6.4.0 document is a 6.4.1 document.

- In a scenario's `then`, an event's `data` names what the event carries; `null` means the field is unset (left out,
  or null), and a field not named is not stated (`eventRef.data`'s description). A generator that checks scenarios
  compares the fields named (pocketcqrs v0.38.0 fails a scenario whose data the generated code does not write).
- `outcome-copies.json` gains `shipped-unlabelled`: a copy of a state field no event set, and of a command field not
  given, leaves the event's field unset, so every generator's test of the example checks it.
- `order-fulfillment.json` (both layouts): Shipment Notified, Partner Notification Abandoned, Order Delivered and
  Delivery Overdue declare the `orderId` their scenarios show them carrying. They declared no fields, so no generator
  could write it.
- `state-ownership.json`: the approval scenarios no longer name `approvedBy`'s value. A host stamps the command's actor,
  which no rule in the document can say.

## 6.4.0 — an outcome's `set` copies a field of the state or the command

An alternative's `set` may give an event field the value of a field of the aggregate's own state, as folded before the
command (`{"state": "label"}`), or of the command (`{"command": "carrier"}`), as well as a literal. Before, an event
was filled only from the command's fields of the same name and from literals, so a decision whose event needed something
the aggregate already held (the offering an entitlement is for, the processor's checkout a record keeps) had to be
written by hand, and a command field could not appear under another name. Copies only, no expressions; a state field no
event has set leaves the event field unset. Additive: every 6.3.0 document is a 6.4.0 document. Example:
`schema/examples/outcome-copies.json`.

## 6.3.0 — a read model anyone may read

A read model may say `"public": true`: anyone, signed in or not, may read every row. Before, a read model that said
nothing about access was left to a generator's default, and a page meant to be public (a feedback demo's results)
depended on a default that changed between generator versions (pocketcqrs v0.34.0 made the unsaid case signed-in only).
Now it is said, so regenerating keeps it. It cannot be combined with `requiredRole` or `selfAccess`, which narrow who
may read; nothing personal belongs in a public read model. Additive: every 6.2.x document is a 6.3.0 document.

## 6.2.1 — coordinating document 0.3.1: a message names its sender by its document id

The EventModel schema is unchanged at 6.2.0; `architecture.schema.json` goes to 0.3.1.

**A change on the wire:** an `edgeMessage`'s `system` is the sending system's EventModel document id, never the name a
connecting document gives it. Before, generators stamped the view's name, which matched the document id only when a
view named the system by its id. A sender built from its own document alone knows only its id, and two views may name
one system differently, so the id is the one name every party has. A receiver turns each view's name for a sender
into that sender's document id. A carrier that names anything by the sender (a stream, say) follows the new name, so
a link whose view named its sender otherwise has both ends redeployed together, or its old messages drained first. A
placeholder has no document and so no id: an edge from one is not carried until its document exists. The field's
name and shape are unchanged.

## 6.2.0 — systems in their own repositories: `expects`, a `then` that records nothing; coordinating document 0.3.0

**Additive (EventModel 6.2.0):**
- `expects`, a top-level section: what this system relies on from others, by each system's document id, its
  `writtenAgainst` release tag, and the public events it uses with only the fields it relies on (name, type, and
  cardinality where it matters). It is the receiver's own copy of part of another system's contract, kept apart
  from its own events: nothing in the system can append an expected event. Absent or empty when it relies on no
  other. A document checked alone is never refused for it.
- A `stateChange` scenario's `then.events` may be empty: **accepted, nothing recorded**, the scenario of an outcome
  whose `eventIds` is empty (3.12.0). It is an assertion: a check passes only when the command is accepted and
  records exactly no events, so a forgotten event or a refusal fails it. A refusal stays an `error` scenario. A
  message that means nothing to its receiver (a purchase of a product with no feedback form) is accepted this way
  rather than refused.
- A public event's marker may list the **fields it publishes**: `"public": { "version": 1, "fields": ["memberId",
  "branchId"] }`. Those fields of the event leave the system over an internal edge, and nothing else of it; an edge
  may read only those. So the system's own document says what leaves it, personal data included, and its build
  needs no other document. Without the list, what leaves is what the edges from the event map (6.1.0). An outside
  output (an external edge) is the system's own and is not governed by it. Commands' public markers are unchanged.
- A split document's manifest carries `expects` inline, like `dataSubjects` (`manifest.schema.json`); `split.js` and
  `join.js` carry it, and `npm run roundtrip` covers documents that state it.

**Additive (coordinating document 0.3.0):**
- A system may be named **by release**: `"release": { "system": "<document id>", "tag": "<release tag>" }`, beside
  `document` (a path in this repository) and `placeholder`. Where its repository is stays out of the document: the
  checker takes the installation's own map (`--systems <file>`) and reads the document as it was at that tag.
- `architecture-check.js` checks (`release`, `expects`): a system named by release is found through the map and its
  document at that tag is the system it claims to be. Wherever an expectation is stated, it names a system here,
  which publishes that event at that version with each relied-on field of the same type, and an edge here carries
  it; a system never expects from itself. An edge into a system named by release is one it states an expectation
  for, and reads only the fields listed. An expectation written against another tag is a note, not a refusal. A
  repository's own coordinating document (systems by path, stating no expectations) checks as before.
- Published fields (check `public`): a public event lists only its own fields, and an edge from it reads only those
  (an expectation, too, relies only on those); a system named by release lists them for each event an edge uses,
  since its build reads only its own document. An edge's examples translate exactly what the marker lists. A
  placeholder publishes exactly the fields it lists.
- `examples/links/`: the library's members and lending, each in its own repository; `npm run test:links` builds a
  git repository per system, tags it, and holds each rule to failing when broken.
- **Several views, and how far a check reaches.** The installation's map may list the connecting documents it holds
  (`"views": [...]`); a check reads each, and two views name the same system when they name the same document id.
  A connecting document checked alone is asked whether each of its links is right, and judges only the systems it
  names by path (its own). Judging a system asks the "is anything missing?" rules of it (`received`, and an
  expectation carried and of a system some view names) over every link into it in every view read. `--system <id>`
  judges that system instead, and `--reach` says how far: `short` (the default) the systems named; `full` and
  everything they depend on; `complete` everything connected to them, each judged once, with every link touching
  them. With nothing named (no document, no `--system`) the check is the whole installation, complete, and every
  system the map lists must be named by some view. New checks: `views` (an edge id is one link with one translation
  in every view; a system is one document in a run) and `reach`/`complete`. A view that cannot be read, or that
  names a system it does not hold, is refused whatever is judged; a document another view names that cannot be read
  is refused only when a link judged needs it. A repository's own coordinating document, checked alone, checks as
  before.
- **A stale view is ratified, not refused.** When views give one system different documents (two releases, or a
  release in one and the working copy by path in another), the newest is read, found by history: a release is its
  tag's commit; a document by path is its checkout's HEAD, or newer than HEAD with changes not committed, and only
  when it is the document the installation's map gives for that system. The older view's links judged here are
  checked against the newer: when they hold, a `views` note says it is ratified and should be brought up to date by
  the repository holding it; when one fails, it is refused. When which is newer cannot be told (diverged histories,
  a copy that is not the map's document, changes not committed on the older commit), the views are refused.
  Ratifying never rewrites a view.
- `examples/reach/`: six systems of a shop in two views (orders → payments → warehouse → delivery, and warehouse →
  invoicing → ledger); `npm run test:reach` breaks one thing at a time and holds each reach to refusing exactly what
  it should see, nested (`check:reach` checks the whole installation).

## 6.1.1 — coordinating document 0.2.0: an edge's examples, and the message on the wire

The EventModel schema is unchanged at 6.1.0; `architecture.schema.json` goes to 0.2.0.

**Additive:**
- An internal edge's `examples`: given a source event's data, then the command the receiver sends (its target id and
  fields, exactly). `architecture-check.js` runs them (check `examples`), and each generator runs the same ones
  against its generated translation, so they cannot disagree. A field the edge does not map (personal data, say)
  belongs in `given`: the example then proves it does not cross.
- `edgeMessage`: the message that crosses between two systems, whatever carries it. It is the source event's id,
  system, event and public version, and only the fields some internal edge from that event maps. It is not part of a
  coordinating document; it is the contract both runtimes send and read, so either can be on either end of an edge.
  It names no subject, stream or credential.

## 6.1.0 — a command another system sends needs no screen

**Additive (relaxed):**
- A `stateChange` slice may name neither `screenId` nor `ingressId` when its command is `public`: another of your
  systems sends it, over a coordinating document's internal edge. Before, it had to sit on a screen, as if a person
  sent it. The edge is named once, in the coordinating document; the system's document still never refers to another
  system. A slice may still not name both. A slice with neither whose command is not public is refused by a lint (the
  schema cannot see the command), and `architecture-check.js` refuses one that no internal edge reaches (check
  `received`).

## 6.0.0 — the document names messages, never their sources

The boundary rule (a model says that a message enters or leaves and what it means, never where it comes from or how
it is carried) applied to the parts added in 3.4.0–3.6.0. See `docs/design-notes.md`.

**Breaking (removed):**
- An ingress's `verification` and `deliveryIdField`: how a message is checked and de-duplicated on the way in is its
  source's, configured by surface tooling, which names the ingress by id. An ingress is now a name, a description and
  a swimlane.
- `schedule` on an automation (`cron`, `timeZone`), and with it automations started by time. Something started by time
  is an outside input: a `stateChange` slice with an `ingressId`, whose command carries today's date (a decider never
  reads the clock). How often its source sends it is surface tooling's. Every automation now has `triggerEventIds`.
- `delay.cancelledByEventIds`: the decider's own checks already make a late message harmless, so cancelling was only
  the scheduler being tidy. A delay keeps its length (`after` or `at`): that rule is the business's.
- A scenario's `elapsed` step in `given`: commands carry the date, so a scenario sends a later date instead, and "a
  decider never reads the clock" holds in tests too.

**Additive:**
- `outputs`: a message leaving after an event with nothing coming back (a notification, a publish), the mirror of
  `ingresses`. Each names its swimlane, `triggerEventIds`, and optionally `fields`, what leaves, so personal data
  leaving the system is visible in the model. Nothing is generated from it; its carrier is surface tooling's. A
  hotspot may target an output.
- `requiredOwnership.message` with `via`, as a `scope` has had since 4.0.0: an ownership refusal through a read model
  has its own wording, so an error scenario can expect it.

**Moving a 5.x document:** delete the four removed keys; turn a scheduled automation into an ingress-started
`stateChange` slice whose command carries the date; write any `elapsed` scenario as a command with a later date.
`examples/order-fulfillment.json`: the carrier webhook loses its verification, the scheduled reconcile slice is gone,
the overdue timer loses its cancellation and its scenario its `elapsed`, and the order confirmation is an output.
`manifest.schema.json` and `scripts/split.js` know the `outputs` registry.

## 5.0.0 — an automation names where its command goes

**Breaking:**
- `targetIdField` on an automation slice, **required on every automation started by an event** (one with
  `triggerEventIds`; a scheduled automation has no trigger event and doesn't take it). It names a field that every
  trigger event carries, and its value is the id of the stream the command acts on: the same stream a command sent
  directly with that id reaches. The command declares the same field with `idAttribute: true`.
- Before, the document didn't say, and each generator derived the stream: the trigger's own stream when the command
  was on the same aggregate, otherwise a prefix plus the trigger event's id or its stream's id. That reached a new
  stream each time, never an existing one named by a field (a customer, by `customerId`, from a payment). A model
  could pass every scenario with its commands going to the wrong stream. That rule is gone: the field is the only
  rule.
- **Every 4.x document with an automation started by an event must add `targetIdField`**, and its trigger events
  and command must carry that field. Any other 4.x document validates unchanged.
- **An automation that creates something new for each trigger event** (a notification for each comment) now needs
  the trigger to carry that new thing's id (a `notificationId` or `commentId` on the comment). Before, the
  generator made one up from the event's own id; now the model says it.
- JSON Schema can't check that the field is on the trigger events and the command. The generators do, and verify
  checks that each automation scenario's command carries the trigger's value.

**Examples:**
- `examples/order-fulfillment.json` (and its split form): the three automations started by an event name
  `"targetIdField": "orderId"`, and the events and commands they use carry `orderId` as their identity.

## 4.2.0

**Additive (non-breaking):**
- `public` on an event or a command: `{ "version": <integer ≥ 1> }`, marking it part of the system's public contract
  at that version. Only a public event or command may be used by another system, through a coordinating document's
  edge; anything unmarked is private and free to change. A public event changes only by a new version. It changes
  nothing a generator makes.
- **A second schema, `architecture.schema.json` (`architectureSchemaVersion` 0.1.0): the coordinating document.**
  The systems that work together (each an EventModel document, or a placeholder for one not written yet), the edges
  between them and across the edge of the whole (`internal`; `external` as `input`, `output` or `call`), and named
  flows through the edges. An edge never says how it is carried. `scripts/architecture-check.js` checks the
  cross-references and four rules (the receiver owns the translation; the target id comes from the source event;
  only public events and commands, at their version; personal data only into a system with erasure), and reports
  coupling per system. `examples/architecture/` is a worked example; `npm run test:architecture` breaks it one way
  at a time and expects each to be refused. See `docs/design-notes.md`.

## 4.1.0

**Additive (non-breaking):**
- `when.role` on a command scenario (`stateChange` or `error`): the role the actor holds when sending the command,
  as a view scenario's `caller.role` already is for a query. A check runs the command's authorization with it:
  `requiredRole` and `fieldGatedRole` must admit it, and a `requiredOwnership` or `scope` whose `bypassRoles` name
  it is skipped. Without it a scenario means what it did: an actor holding the command's required roles and none of
  its bypass roles. So a scenario can now show a bypassing role at work (a coordinator approving at any branch), and
  a role being refused.
- `examples/state-ownership.json`: the approval scope has `bypassRoles: ["coordinator"]`, with a scenario of a
  coordinator approving at a branch they don't volunteer at.

## 4.0.0

**Breaking:**
- `command.scope.memberOfVia` requires `actorField`: the field of the membership read model that holds a member's
  actor id. A scope allows the command when the membership read model has a row whose `matchField` equals the value
  `resolveVia` found and whose `actorField` equals the command's actor. Before, the document named only the matched
  field, so which field held the member was left to each generator's convention. A 3.x document with a `scope` must
  add `actorField`; any other 3.x document validates unchanged.

**Additive (non-breaking):**
- `command.scope.message`: the refusal's message when the actor is not a member. A generator's authorization
  refuses with it, so a scenario can expect a scope refusal by its message, as it does any other.

**Examples:**
- The examples describe neutral domains (equipment hire, a support desk, a venue's bookings, a grant fund, delivery
  runs, a tool library). They demonstrate the same features as before.
- `examples/state-ownership.json` also demonstrates a command `scope` with `actorField` and `message`.

**Clarified:** a command's authorization declarations (`requiredRole`, `fieldGatedRole`, `requiredOwnership`,
`scope`) combine: every one declared must hold. See `docs/design-notes.md`.

## 3.17.0

**Additive (non-breaking):**
- `readModel.projection`: `"generated"` (the default) or `"hand"`, a read model built by a hand-written projection
  because no declaration expresses it (a join across streams, say). A generator still generates its query route; a
  check running only generated code reports its view scenarios as needing a host (HAND), and a host check runs the
  host's own projection against them.
- `examples/hand-projection.json`: orders placed after their day's dispatch closed.

## 3.16.0

**Additive (non-breaking):**
- `readModel.rowsPerListItem` (`listField`, `groupBy`): one row per group of a stream's list items, in place of one
  row per stream. Each carrying event replaces the stream's list; an item's `groupBy` subfield names its group; a
  row is keyed `<stream>|<group>` and holds the group's items, the group's value, and the stream's other fields.
  An item without the subfield is in no row. A `removedByEventIds` event removes all of the stream's rows. Not with
  `rowKeyField`.
- `derivation.kind: "sumOfItems"` (`subfield`), with `rowsPerListItem` only: the sum of a subfield over the row's
  items, absent unless every item carries it.
- `derivation.kind: "byEvent"` (`values`): a literal per event, such as a status (`toggle` is the 0/1 case). An
  event not named leaves the field as it was.
- `examples/rows-per-list-item.json`: a delivery's loads per depot.

## 3.15.0

**Additive (non-breaking):**
- `requiredOwnership.stateField`: the field of the aggregate's own state (folded from its own events) that names
  the owner. The aggregate's decision compares it with the command's actor and refuses anyone else, as forbidden
  rather than invalid, with `message` if given. No read model is consulted, so the first command after a create is
  never refused while a projection catches up, and a change of owner takes effect at once.
- `requiredOwnership` is now either `via` (a read model, as before, with optional `bypassRoles`) or `stateField`
  (with optional `message`), never both. `bypassRoles` stays with `via`: a decision knows its actor, not their
  role.
- `examples/state-ownership.json`: a loan request changed only by the member who made it.

## 3.14.0

**Additive (non-breaking):**
- `readModel.rowKeyField`: the field of each event a read model is built from (and removed by) that names the row
  it updates, in place of the event's stream. Without it, a row is a stream, as before.
- The use: one stream that holds many rows' events, such as a grant round recording an award per recipient. Every
  one of those events must carry the field. `examples/repeated-outcomes.json` gains an `awards` read model, one row
  per award.

## 3.13.0

**Additive (non-breaking):**
- An alternative in `outcomes` (the object form) may list `repeated` events: events that occur **zero or more
  times**, one per item, each in its place in `eventIds`' order. Each must be one of the alternative's `eventIds`.
- How many, and their values, are hand-written: a generator emits a hook for them, as for `when: "hand"`.
- The use: one decision that records something for each of several people, where each person's data must be its
  own event (a PII value is encrypted under one subject's key). New example `examples/repeated-outcomes.json`.

## 3.12.0

**Additive (non-breaking):**
- An alternative in `outcomes` may be an object, `{ "eventIds", "description"?, "when"?, "set"? }`,
  as well as a list of ids (3.3.0's form, unchanged in meaning).
- `when` says when the alternative applies:
  - a list of `{ "all": [conditions] }` groups, with the conditions of `refuseWhen`: it holds when any group
    holds;
  - or `"hand"`: the condition is hand-written, because it depends on a calculation the model doesn't describe.
    A generator emits a hook for it rather than a rule.
- When any alternative has a `when`, the alternatives are tried in order after the command's refusals; the first
  whose `when` holds is the result, and the last has none (the default). So the same command and state always
  give the same events.
- `set` fixes field values on an alternative's events, by event id then field (`{ "booking-flagged": { "reason":
  "long-hire" } }`).
- New example `examples/conditional-outcomes.json`, with a declared condition and a hand-written one.
- The need: a record that is made and flagged for review in one decision. 3.3.0 could list the two alternatives but
  not say which applies, so generators refused it.

**Not enforced here:** that the last alternative has no `when`, that the ids in `eventIds` and `set` belong to
the slice, and that each field named exists. Reference checks, for a generator or a lint.

## 3.11.0

**Additive (non-breaking):**
- A `refuseWhen` condition gains four numeric operators: `lessThan`, `atMost`,
  `greaterThan` and `atLeast`. Each compares the field with a number, or with the value of
  another numeric `state` or `command` field.
- A comparison with an unset value never holds. A rule that also refuses a missing value
  says so with a separate `is: notSet` rule.
- `examples/refusals.json` uses them: "duration must be positive" is `atMost: 0` (it was
  `equals: 0`, which let negative durations through), and a new rule refuses more than 24.
- The need: range rules, such as a conversion rate that must be more than 0, or a VAT
  percentage from 0 to 100. As hand-written guards, the generated stand-ins couldn't see
  them.

## 3.10.0

**Additive (non-breaking):**
- `command` gains `refuseWhen`: rules that refuse the command. Each rule has a `message`
  and `all`, a list of conditions that must all hold for it to refuse. Rules are checked
  in order, after the create and exists checks. The first rule that holds refuses the
  command with its message. A scenario of kind `error` names that message.
- A condition reads one field: `state` (a field of the aggregate's state, folded from
  its own events) or `command` (a field of the command). It applies one operator:
  - `is`: `set` or `notSet`;
  - `equals` or `notEquals`: a literal, or `{ "state" | "command": field }`;
  - `contains`: a list field holds a literal, or the value of another field (so a
    stream can refuse an id it has already recorded).
- Rules see only the aggregate's own stream and the command. A rule that needs another
  aggregate's state belongs in a process manager or a stream that owns it, never in a
  read model on the write path.
- **Generators must refuse what they can't apply.** A runtime that cannot generate a
  declared refusal must refuse to generate, never drop it.
- A command scenario's `when` may name its `actor` and the time it happens (`at`), for a
  harness that runs a host's own deciders: they record who and when on events, so a
  worked example that checks values has to fix both.
- New example `examples/refusals.json`: a room booking held by one event plan at a time,
  and frozen while held. The other examples are bumped.
- Raised 2026-10-10: every guard of this kind was hand-written, so a scenario harness
  (which runs the generated decider) reported them all as failures.

## 3.9.0

**Additive (non-breaking):**
- `readModel` gains `removedByEventIds`: events that each remove the row they target. A
  row is targeted the way the read model's seed events target it, by the event's own
  stream id. A later seed event for that stream creates the row again. Each id should
  also be in `builtFromEventIds`.
- Without it, nothing could say "this event takes the row away". `endsStream` (2.2.0) is
  about the write side's `Exists`, not read models. So every runtime hand-wrote the
  delete, or forgot to.
- Example `read-access.json`: unassigning a team lead removes the row, and with it the
  access the row granted (a 3.8.0 granting scope through that read model).
- Raised 2026-10-09: a member unassigned from a team kept their team-members row, and with
  it access to the team's documents. Four other projections in the same model already
  hand-wrote this delete.

## 3.8.0

**Additive (non-breaking):**
- `readModelScope` gains `grantsAccess` (boolean, default `false`). When it is `true`,
  the scope's param always names the caller: its value is the caller's own subject id,
  and whatever value the request sent is ignored. A caller who does not hold the read
  model's `requiredRole` may also see the rows this scope admits for them. "The
  tickets of teams I lead" is the example: a scope through a team-leads read
  model.
- `readModelSelfAccess` gains `param`, an optional query param. When a request carries
  it, any caller is narrowed to their own rows, role holders included, and its value is
  ignored. Without it, a supervisor on their own "my tickets" page sees everyone's
  rows, because holding `requiredRole` shows every row.
- `readModelQuery` (a stateView scenario's `when`) gains `caller`: `{ "subjectId",
  "role"? }`, the caller the scenario reads as. Leaving it out keeps the old meaning: a
  caller who holds `requiredRole`.
- **The access rule, now stated whole:**
  - A caller holding `requiredRole` sees every row; params only narrow.
  - Any other signed-in caller sees the rows whose `selfAccess.subjectField` is their
    subject id, together with the rows each `grantsAccess` scope admits for them;
    params narrow within that.
  - A read model with neither `selfAccess` nor a `grantsAccess` scope refuses them, as
    before.
  - A read model without `requiredRole` but with `selfAccess` or a `grantsAccess` scope
    has no role holders, so every caller gets the second rule (as 3.2.0 already said for
    `selfAccess`). A read model that declares none of the three is unchanged: every
    signed-in caller sees every row.
- **Generators must fail closed.** A runtime that cannot apply a declared access rule
  must refuse to generate, or refuse the query. It must never serve the rows unscoped.
- New example `examples/read-access.json`; the order-fulfillment examples are bumped.
- Raised 2026-10-09: hand-written routes scoped a caller without the role only when the
  client sent the scope param, so a caller who left the param out read everyone's rows.

## 3.7.1

**Clarification (no schema shape change):**
- **`dataSubjects.erasure` authorises a request for erasure, never erasure itself.**
  3.2.0 described it as saying who may call the runtime's `EraseSubject`. Runtimes now
  govern erasure: a request is checked against the system's retention duties and can
  be held (or blocked by a legal hold) before the key is destroyed. So `self` and
  `roles` authorise the command that *starts* that process (`RequestErasure` in
  dotnetcqrs). Holding, approving, legal holds and direct erasure (`EraseSubject`,
  which skips the retention check) are host policy and are never declared in a
  document. Read the old way, `self: true` would have let a person destroy their own
  key the moment they asked. A system with nothing to retain approves requests at
  once, so "delete my account" behaves the same there.
- **A data subject belongs to one partition.** With `partitioning`, the same person in
  two partitions (or in two systems) is two data subjects, each with its own key and
  its own erasure process. Systems that share data pass an erasure on by sending the
  other system a request, which its own retention check then rules on; they never
  share keys or erase each other's data directly.
- Documents need no change: anything valid under 3.7.0 is valid under 3.7.1. The
  `eventModelingSchemaVersion` default and both order-fulfillment examples are bumped.

## 3.7.0

**Additive (non-breaking):**
- New top-level `partitioning`: `{ "key", "description"?, "crossPartitionRoles"? }`.
  When it is present, every stream and every read-model row belongs to one
  partition, unless the element opts out. Tenancy is the usual case: each tenant is
  a partition.
  - `key` names the partition key (for example `tenantId`). It lives in each event's
    metadata, not in `fields`, so no element can forget to carry it.
  - A command runs in the partition of whatever sent it: the caller (resolved by the
    host, like the actor id), an ingress (resolved by the host's adapter), the event
    that triggered an automation or started a timer, or the read-model row a schedule
    is working through.
  - A partitioned read model returns only the caller's partition. Roles in
    `crossPartitionRoles` (an operator, say) see every partition. `requiredRole`,
    `selfAccess`, `scopes` and `filters` then narrow the result as before.
- Events, commands and read models accept `partitioned: false` to opt out, for things
  that genuinely span partitions (the tenants themselves, shared infrastructure).
- Automation slices accept `partitionFrom`: a field of the trigger event naming the
  partition, for when a partitioned command is started by something that has no
  partition (a global event).
- Without `partitioning`, nothing changes. Split documents carry `partitioning` inline
  in the manifest; `manifest.schema.json`, `split.js` and `join.js` are updated.
- Raised by multi-tenant systems that need tenancy in the data model from day one,
  because adding it after events exist is a migration.

**Examples:** `order-fulfillment` is partitioned by `shopId`, with `operator` able to
read across shops. Both order-fulfillment examples are bumped to `3.7.0`.

**Not enforced here:** that a command and its events agree on `partitioned`, that
`partitionFrom` names a field of the trigger event, that a partitioned command is never
started from a context with no partition and no `partitionFrom`, and that no field
shares the key's name. Checks for a lint. `partitioned` and `partitionFrom` are
accepted, and mean nothing, in a document without `partitioning`.

## 3.6.0

**Additive (non-breaking):**
- Automation slices gain `effect`: the automation does something in the outside world
  (calls an API, starts a container, sends an email) before reporting back. It has a
  required `swimlaneId` (the external system), an optional `description`, and a
  required `gaveUp`.
  - The slice's own `commandId` and `resultEventIds` report **success**: the command
    the runtime sends once the outside world has answered.
  - `gaveUp` (`commandId`, `resultEventIds`, optional `outcomes`) reports that the
    runtime **stopped trying**. Failing and timing out are one outcome here, with the
    reason in the command's data, since the domain rarely treats them differently.
  - The request itself needs no new element: it is the trigger event (or timer, or
    schedule) that started the automation.
- Timeouts, retries, backoff and attempt tracking are **not** in the document. The
  runtime owns them, and the host configures them. Any lifecycle records the runtime
  keeps (attempts, timeouts) are its own, like the `DataSubject` stream.
- Raised by a system whose deploy pipeline is mostly calls that take
  seconds to minutes and can succeed, fail or never answer, and the schema had no way
  to say an automation calls out at all.

**Examples:** `notify-shipping-partner-slice` is now an effect. Its success command is
renamed `record-partner-notified` (from `notify-shipping-partner`), and it gives up with
`record-partner-notification-abandoned` → `partner-notification-abandoned`, with a
scenario for each. Both order-fulfillment examples are bumped to `3.6.0`.

**Not enforced here:** that `effect.swimlaneId` names a `system` swimlane, and that the
`gaveUp` ids exist. Reference checks for a lint.

## 3.5.0

**Additive (non-breaking):**
- Automation slices can be started by time. Either way, the result is still a
  command that a decider can reject.
  - **`delay`** (with `triggerEventIds`): each trigger event starts a timer, and
    when it goes off the automation runs. `after` gives a duration, or `at` names a
    field of the trigger event holding the time. By default the timer belongs to the
    trigger's stream; `key` names a field to attach it to instead, such as
    `customerId`. A later trigger with the same key restarts the timer, and any of
    `cancelledByEventIds` with the same key cancels it.
  - **`schedule`** (instead of `triggerEventIds`): `cron`, a five-field cron
    expression, and an optional `timeZone` (IANA name, default `UTC`). With
    `readModelId`, the command is sent once per row; without, once per tick.
  - An automation slice now needs exactly one of `triggerEventIds` and `schedule`.
    `delay` needs `triggerEventIds`.
- Durations are ISO 8601, limited to weeks, days, hours, minutes and whole seconds
  (`P5D`, `PT30M`, `P1DT2H`). A day is exactly 24 hours. Months and years are left
  out, because "a month later" needs calendar rules.
- A duration or cron expression can be a literal, or
  `{ "setting": "<name>", "default": <value> }`. The host can change a named setting
  without changing the document, and the default keeps the document runnable as
  written.
- Scenarios: `given` can contain `{ "elapsed": "<duration>" }` between events,
  meaning that much time passes there. This works in any scenario, since a decider
  guarding on time needs it too.
- Raised by checkout expiry, drip sequences, certificate renewal and reconcile
  loops.

**Examples:** `delivery-overdue-slice` flags an order not delivered or failed
`deliveryOverdueAfter` (default `P5D`) after shipping, with an `elapsed` scenario.
`reconcile-shipments-slice` retries shipping every row of `pending-shipments` on
`shipmentReconcileCron` (default every 15 minutes). Both order-fulfillment examples
are bumped to `3.5.0`.

**Not enforced here:** that `at`, `key` and the cancelling events' key field name
fields of those events, and that a cron expression is valid beyond having five
fields. Checks for a lint or the host.

## 3.4.0

**Additive (non-breaking):**
- New top-level registry `ingresses`: a place where a third party (a payment
  processor, a carrier, a certificate authority) calls into the system. It is the
  machine counterpart of a `screen`. Each ingress has a `name`, an optional
  `description` and `swimlaneId` (the external system's lane), and two required
  properties:
  - `verification.scheme`: the name of the signature scheme every call must pass,
    such as `hmac-sha256`. The host maps the name to a verifier and holds the secret;
    a secret can never be written into a document.
  - `deliveryIdField`: the command field holding the sender's own id for the call.
    Senders redeliver, so a repeated id is answered from the first result and never
    dispatched twice.
- A `stateChange` slice now names exactly one entry point: `screenId` or
  `ingressId`. Before 3.4.0 `screenId` was required, so a command called by a third
  party had no slice it could belong to.
- Hotspots can target an `ingress`. Split documents keep `ingresses` in their own
  registry file; `manifest.schema.json` and `split.js` are updated.
- Raised by payment-processor webhooks and provider callbacks.

**Examples:** a `carrier-webhook` ingress from the shipping partner feeds a new
`record-delivery-slice`: `record-delivery` emits `order-delivered` or
`delivery-failed`, with a success scenario and an error scenario. Both
order-fulfillment examples are bumped to `3.4.0`.

**Not enforced here:** that `ingressId` names an ingress, and that `deliveryIdField`
names a field of every command the ingress feeds. Reference checks for a lint.

## 3.3.0

**Additive (non-breaking):**
- `stateChange` and `automation` slices gain an optional `outcomes`: a list of
  alternatives, each a list of events emitted together. `[["a", "b"], ["c"]]` means
  "A and B together, or C alone". An empty alternative, `[]`, is a success that emits
  nothing, such as an idempotent repeat.
- `eventIds` (and `resultEventIds`) keep their meaning: every event the command can
  emit. Without `outcomes`, whether those events come together or as alternatives is
  unspecified, as before.
- Raised by a design that specifies aggregates as bounded state machines: a
  transition emitting `A and B` looked identical to one emitting `A or B`, so the
  difference could only be written in prose.

**Examples:** `auto-ship-slice` declares `[["order-shipped"], []]`: it ships the order,
or emits nothing when the order has already shipped. Both order-fulfillment examples
are bumped to `3.3.0`.

**Not enforced here:** that every id in `outcomes` is in `eventIds` (or
`resultEventIds`), and that together they cover it. Reference checks for a lint.

## 3.2.0

**Additive (non-breaking):**
- `readModel` gains `selfAccess`: `{ "subjectField", "via"? }`. A caller holding the
  read model's `requiredRole` sees every row, as before. Any other signed-in caller
  sees only the rows whose `subjectField` equals their own subject id. Any read model
  can declare it, not only ones holding PII ("my orders" needs it as much as "my
  profile").
  - Without `via`, the caller's id (as the host authenticates it) is their subject id.
  - With `via` (`readModelId`, `keyField`, `ownerField`, the same shape as
    `command.requiredOwnership.via`), the caller's subject ids are the `keyField`
    values of the rows in `readModelId` whose `ownerField` equals the caller's id.
    It exists because a subject id need not be the login id: erasure is final per
    subject, so a person who comes back is a new subject.
  - With `selfAccess` and no `requiredRole`, every caller is limited to their own rows.
  - It narrows `scopes` and `filters`, never widens them.
- New top-level `dataSubjects`, holding `erasure`: `{ "self"?, "roles"?, "via"? }`,
  which says who may call the runtime's built-in `EraseSubject`. `self: true` lets a
  subject erase themselves (resolved as above, `via` included); `roles` lists roles
  that may erase anyone. At least one of `self: true` or `roles` is required, and
  `via` is only accepted with `self: true`. Without the declaration nothing changes:
  authorizing `EraseSubject` stays the host's job. Re-authentication and confirmation
  are always the host's. This is a declaration, not a modelled data-subject
  lifecycle (that stays a runtime concern).
  **Corrected in 3.7.1:** the declaration authorises the *request* that starts
  erasure (`RequestErasure` where the runtime governs erasure), never `EraseSubject`.
- Split documents carry `dataSubjects` inline in the manifest, like `swimlanes`.
  `manifest.schema.json`, `split.js` and `join.js` are updated to match.
- Raised by generator work: a person reading or erasing their own
  data (GDPR access, portability and erasure) had no way to be declared. The
  command side has had `requiredOwnership` since 2.5.0; the read side had only
  "this role sees every row".

**Internal, no document-visible change:** `command.requiredOwnership.via`'s shape
moves to a shared `$def`, `ownershipVia`, now also used by `selfAccess.via` and
`erasure.via`.

**Examples:** `order-summary` gains `customerId`, `requiredRole: "support"` and
`selfAccess` on `customerId`, and the document declares
`dataSubjects.erasure` with `self: true` and `roles: ["support"]`. Both
order-fulfillment examples are bumped to `3.2.0`.

**Not enforced here:** that `subjectField` names a top-level field of the same read
model, and that `via.readModelId` names an existing read model with `keyField` and
`ownerField` among its fields. These are reference checks for a generator or lint,
like `piiSubject`.

## 3.1.1

**Clarification (no schema shape change):**
- The `match` normalizers are now defined exactly, with test vectors, in
  `docs/design-notes.md` (v3.1.1). A hashed index only matches when every
  implementation normalizes byte-identically, and v3.1.0's definitions were loose
  enough for two implementations to disagree silently.
- `caseFold`/`email`: NFKC, then invariant one-to-one lowercase per code point (not
  full case folding, so `ß` stays `ß`; `U+0130` is left unchanged), then trim.
- `personName`: `caseFold`, then NFD, drop non-spacing marks, collapse whitespace,
  then NFC.
- `phone`: keep a leading ASCII `+`, keep ASCII digits, drop everything else. No NFKC
  and no country inference, so a local and an international form of one number don't
  match. v3.1.0's "E.164 digits" wasn't implementable without a country.
- Documents need no change: anything valid under 3.1.0 is valid under 3.1.1. The
  `eventModelingSchemaVersion` default and both order-fulfillment examples are bumped.

## 3.1.0

**Additive (non-breaking):**
- `readModel.filters` gains a second kind, `match`: a field that can be searched by
  a query param. It takes a required `mode` (`exact`, `prefix`, `contains`) and
  optionally `normalize` (`none`, `caseFold`, `email`, `phone`, `personName`;
  default `caseFold`) and, for `prefix` only, `minPrefixLength` (at least 2;
  default 3).
- A document declares *how a field is matched*, never how it is stored. For a
  `pii: true` field, generators choose the least-revealing index that satisfies the
  mode: a keyed hash for `exact` and `prefix`, and normalized plaintext only for
  `contains`. They delete a data subject's index entries when that subject is
  erased. See `docs/design-notes.md`, v3.1.0.
- `phonetic` matching is deliberately **not** in this version. It needs one
  algorithm pinned identically across implementations, and will come in a later
  minor version once a real document needs it.
- Raised by generator work: a PII field is stored encrypted, and
  the same value encrypts differently every time, so before this change it could
  not be searched at all, and nothing in a document could say it should be.

**Examples:** `pending-shipments` gains `orderId`, `customerId` and a PII
`customerEmail`, plus an `exact` email match filter. Both order-fulfillment
examples are bumped to `3.1.0`.

**Not enforced here:** that `field` names a field of the same read model, and that
`prefix`/`contains` target a `string` field. Both are reference checks for a
generator/lint, like `piiSubject`.

## 3.0.0

**Breaking:**
- `field` gains `piiSubject`: the name of a sibling field (same `fields`/`subfields`
  array) whose value is the id of the data subject a PII value belongs to. The value
  is encrypted under that subject's key, so destroying the key (erasure by
  crypto-shredding) makes it unreadable. **Required whenever `pii: true`**, and
  `piiSubject` without `pii: true` is rejected. A 2.x document with a bare
  `pii: true` no longer validates, hence the major bump.
- `piiSubject` names a field only. There are deliberately no sentinels (no
  "aggregate id", no "acting user"). A subject is always a value you can see in the
  payload. See `docs/design-notes.md`, v3.0.0.
- Raised by generator work building crypto-shredding on
  top of `pii`. Until now `pii` was a bare flag, so nothing said *whose* key to use,
  and no default is safe: the aggregate id is wrong whenever a stream holds someone
  else's data.

**Migrating a 2.x document:** for every `pii: true` field, add `piiSubject` naming the
field that holds the owner's id. If the element doesn't carry that id yet, add it as
a field. The worked example did exactly this: `order-placed` gains `customerId`
(which its own scenario already emitted) and `customerEmail` names it.

**Not enforced here:** that `piiSubject` names a field that actually exists on the
same element, and that the named field isn't itself `pii` (a subject id has to stay
readable to find the key). Both are reference checks JSON Schema can't express, so
they belong to a generator/lint, which should error rather than guess.

## 2.7.0

**Additive (non-breaking):**
- `readModel` gains `requiredRole` — the read-side mirror of `command.requiredRole`
  (2.5.0): the actor's own role must be a member of the declared role(s) to query
  this read model at all. Raised 2026-09-08: every generated read-model query
  route required only *an* authenticated actor, never a role, so any signed-in user
  could read any tenant's full data (seen in practice in a browser, not only
  predicted).
- **Internal rename, no document-visible change**: the `$def` backing `requiredRole`
  (`command.requiredRole`, `commandFieldGatedRole.requiredRole`, and now
  `readModel.requiredRole`) is renamed from `commandRole` to `roleRequirement` — it
  was never actually command-specific (already shared by `commandFieldGatedRole`
  before this release), and reads oddly once a `readModel` property references it
  too. `$def` names aren't part of a document's own vocabulary — nothing an author
  writes changes.

A 2.6.0 document validates unchanged against 2.7.0. Consuming `readModel.requiredRole`
(a generated `ReadModelAuthorization` check in every generated query route,
structurally parallel to `CommandAuthorization`) is a generator's
job, not this schema's — same split every other read/write-side capability here has
kept (`filters`, `asOf`, `command.requiredRole` itself).

## 2.6.0

**Additive (non-breaking):**
- `readModelQuery` (a scenario's `when`/`then` for a `stateView` slice) gains an
  optional `asOf` (ISO 8601 date, `YYYY-MM-DD`), sibling to `queryParams`. Meaningful
  only alongside a `filters`-declared (2.4.0) `dateRangePreset` param: when present, a
  verify runner should resolve `last7Days`/`lastCalendarMonth` against `asOf` instead of
  the live clock, letting a scenario pin "today" once instead of drifting out of its own
  window on a rolling cadence. Absent, behavior is unchanged (today's live-clock
  resolution).
- Consuming `asOf` (stubbing the verify-time clock) is a generator's job, not this
  schema's — same split as `filters` itself.

A 2.5.0 document validates unchanged against 2.6.0.

## 2.5.0

**Additive (non-breaking):**
- `command` gains four optional authorization declarations, from a signed-off
  command-authorization design proposal:
  - `requiredRole` (new `$def` `commandRole`: a role id, or a non-empty array of
    role ids) — the actor's own role must match one of them.
  - `fieldGatedRole` (new `$def` `commandFieldGatedRole`: `{ field, value,
    requiredRole }`) — `requiredRole` applies only when the command payload's
    `field` equals `value`.
  - `requiredOwnership` (new `$def` `commandOwnership`: `{ bypassRoles?, via:
    { readModelId, keyField, ownerField } }`) — the actor's own id must equal
    the value of `ownerField` on the read-model row `via` resolves (keyed by
    the command's own target), unless the actor's role is in `bypassRoles`.
  - `scope` (new `$def` `commandScope`: `{ bypassRoles?, resolveVia: {
    readModelId, keyField, selectField }, memberOfVia: { readModelId,
    matchField } }`) — resolves a value from the target's own read-model row,
    then the actor's own id must be a member of the set `memberOfVia`
    resolves for that value, unless the actor's role is in `bypassRoles`.

  `requiredOwnership` and `scope` are kept as two separate declarations rather
  than merged into one — see `docs/design-notes.md` for why (a genuine second
  resolution hop distinguishes them: equality-against-actor vs.
  set-membership).

See `docs/design-notes.md` ("v2.5.0: command authorization") for the full
design rationale, including why `requiredOwnership`'s resolution needed a
read-model `via` lookup rather than a bare field name, and what this addition
deliberately leaves to the host layer (how an actor's role claim itself gets
populated — including for an "administrator" role that lives outside any
`user`-shaped aggregate).

A 2.4.0 document validates unchanged against 2.5.0.

## 2.4.0

**Additive (non-breaking):**
- `readModel` gains an optional `filters` (new `$def` `readModelFilter`, array of
  `{ param, field, kind, presets }`): declares a single-field WHERE-range query filter
  against one of the read model's own columns, with named presets (`last7Days`/
  `lastCalendarMonth`/`custom`, new `$def` `dateRangePreset`) rather than a raw date
  range. `kind` is currently always `"dateRange"` (new `$def` `filterKind`), shaped as a
  discriminator for a possible future second kind.

See `docs/design-notes.md` ("v2.4.0: `readModel.filters`...") for why presets are a
closed enum, the documented (not schema-enforced) runtime `queryParams` value
convention, and why this deliberately does not solve cross-row correlation (a value
falling inside a *different* row's date range).

A 2.3.0 document validates unchanged against 2.4.0.

## 2.3.0

**Additive (non-breaking):**
- `fieldDerivationKind` gains `"groupBy"` — a nested/grouped-rollup fold, computing a
  `cardinality: "list"` field's `subfields` as one row per distinct value of a source
  event payload field (`groupByField`), with each subfield computed within its group by
  an ordinary nested `sum`/`count`/`toggle` `derivation`. `field` gains a matching
  cross-property constraint: `derivation.kind: "groupBy"` requires `cardinality: "list"`
  and a non-empty `subfields`.

See `docs/design-notes.md` ("v2.3.0: grouped-rollup derivation (`groupBy`)") for why
this reuses `field`'s existing recursive `subfields` shape rather than adding a new
`$def`, and for what it deliberately does not solve (row-scoping by date range,
value-filtering contributing events — see the still-open `dateRange` capability).

A 2.2.0 document validates unchanged against 2.3.0.

## 2.2.0

**Additive (non-breaking):**
- `field` gains an optional `derivation` (new `$def` `fieldDerivation`): computes a
  read-model field as a fold over named events instead of copying a same-named
  payload key. Three kinds — `toggle` (`onEventIds`/`offEventIds`/`initial`),
  `count` (`incrementOnEventIds`/`decrementOnEventIds`/`rowKeyField`), `sum`
  (`addOnEventIds`/`subtractOnEventIds`/`amountField`/`rowKeyField`).
- `event` gains an optional `endsStream` (boolean, default `false`) — marks an
  event that resets a stream's synthesized existence to `false`, the write-side
  counterpart of a `toggle`'s "off" event.
- `readModel` gains an optional `scopes` (new `$def` `readModelScope`, array of
  `{ param, via: { readModelId, matchParamTo, selectField, filterLocalField } }`):
  declares that a stateView query param resolves through a different read model
  rather than naming one of this read model's own columns.

See `docs/design-notes.md` ("v2.2.0: derived read-model fields, stream-ending
events, scoped queries") for the four recurring codegen gaps this closes and why
each shape landed where it did.

A 2.1.0 document validates unchanged against 2.2.0.

## 2.1.0

**Additive (non-breaking):**
- `sliceStatus` gains `"accepted"` — the notation-layer value for a slice that has
  been reviewed and signed off for build, distinct from `"review"` (under review,
  not yet agreed) and `"done"` (built). Authoring workflows that move a slice
  `planned → accepted` on committing to build it were producing documents no
  `sliceStatus` value fit, which surfaced as a confusing cascade: an out-of-enum
  `status` fails the `sliceBase` `$ref` inside `slice`'s `allOf`, so its evaluated
  properties are dropped and the sibling `unevaluatedProperties: false` then flags
  `id`/`name`/`swimlaneId`/`chapterId`/`businessCapability`/`status` on every
  slice. The `slice` shape itself was never at fault. See design-notes.md
  ("Slice status has a conventional default...").

A 2.0.0 document validates unchanged against 2.1.0.

## 2.0.0

**Breaking:**
- Removed the `translation` slice pattern and scenario kind entirely
  (`Event(s) → Read Model → Event(s)`, no command). It never had a valid
  Given/When/Then shape once checked against primary EventModeling sources
  (Adam Dymitruk's own article and a canonical worked blueprint) rather than a
  secondary cheat sheet — a Read Model can be consulted for context but never
  originates an Event; only a Command can. A v1 document using
  `pattern: "translation"` will not validate against 2.0.0. See design-notes.md
  ("v2: `translation` removed...").

**Additive (non-breaking):**
- Optional typed `field` system (name/type/optional/cardinality/`idAttribute`/`pii`/
  recursive `subfields`) on `event`, `command`, and `readModel` definitions.
- `automation`'s `readModelId` changed from required to optional, supporting
  stateless boundary-crossing automations ("Bridge") that go straight from event
  to command with no persisted state.
- Optional `aggregate` (string, type-level) tag on `event` and `command`
  definitions.
- A multi-file composition layer: `schema/manifest.schema.json` plus
  `schema/scripts/{split,join,roundtrip-check}.js`, letting a document be split
  into a manifest + one file per registry/slice and joined back losslessly. No
  change to the core document schema's shape.

A v1.0.0 document with no `translation` slices, no `fields`, no `aggregate` tags
validates unchanged against 2.0.0.

## 1.0.0

Initial draft: swimlanes, the 5 elements (Event/Command/ReadModel/Screen/
Automation), 4 slice patterns (State Change/State View/Automation/Translation),
scenarios, and the optional notation layer (hotspots, chapters, actor lanes,
slice status).
