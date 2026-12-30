# Changelog

All notable changes to PocketCQRS. Format loosely follows
[Keep a Changelog](https://keepachangelog.com/); versions match git tags.

## v0.55.0 — a shared row says why, and the order of slices changes nothing

### Added

- **A read model whose rows leave out the id of the event's own record says why** (eventmodelschema 6.10.0, `rowsSharedBecause`). Import and
  verify refuse a document of 6.10.0 or later that says nothing: a second record carrying the same value would write over the first one's row.
  An earlier document gets a warning and still imports.
- **A scenario tells cleared from left out:** `"unset": {"left": "cleared"}` or `"leftOut"` on an event of its `then`, or on a command an
  automation sends. A `null` in `data` still means either. A field the event or command does not have is refused.

### Fixed

- **An automation drawn before the one that records its trigger** was taken to react to its own target's events, so its command was refused:
  "dispatch does not exist". The order of a document's slices no longer changes what is generated. An event recorded by the commands of
  several aggregates is taken to be on the one its `aggregate` names, else the first by name; it was the one drawn last.
- **A `toggle`'s and a `byEvent`'s events must carry a read model's `rowKeyField` too,** as they write its row. Before, such an event stopped the
  projection when it came. dotnetcqrs refused it already.

### Upgrading

- A Go program whose document has such an automation gets its file in another package of `domain/`, under the same name, so it goes on from
  where it was. Delete the file left behind in the old package. A JavaScript one keeps its file.

## v0.54.0 — what a command leaves out stays as it was

### Fixed

- **A field a command leaves out no longer clears what the aggregate keeps** (eventmodelschema 6.9.0). The JavaScript runtime recorded it as
  `null`, which the next fold read as cleared: an item moved to another shelf forgot how many were left. A field a function sets to
  `undefined` is now left out of the event, or of a reactor's command, as `JSON.stringify` does.
- **A number beside personal data, on the Go target,** was recorded as 0 when nobody gave it. It is left out. `events.NewEvent` has a
  `Trim` for it, applied to the encoded `Payload`.

### Changed

- **`null` clears a field, on both targets.** The Go target ignored it, and its refusals read it as cleared, so the two halves of one
  aggregate disagreed. A caller that sends `null` meaning nothing in particular has to leave the field out.
- An automation over rows passes on a `null` its trigger says, as any other automation does; it used to drop it. A list drops
  personal data an event clears.
- An outcome's copy of a state field that was cleared is left out of the event, as one never set is.
- Events already recorded keep what they say. Generate a Go domain again to get this; JavaScript functions get it from the server.
- **Before generating a Go domain with personal data again:** an event of its recorded before this says `null` for a personal field or a date
  nobody gave, and that clears it now. Look for a field given once and left out of a later event.

## v0.53.0 — a rule may count

### Added

- **An outcome's `set` counts a number the state keeps** (eventmodelschema 6.8.0): `{"state": "left", "plus": 1}` or `"minus": 1`, in
  both the JavaScript and the Go a document becomes. A number no event has set counts as 0 there. Until now a count was one line of a
  hand-written hook, which took its whole event out of the document. The import refuses a count of a command's field, and between fields
  that are not `integer` or `long`. A document without a count generates the code it did.

## v0.52.1 — a program that starts to listen later is told what it passed by

### Fixed

- **The import also says what a new listener leaves out.** v0.52.0 compared only what a program sends. One that already listens to a system
  has passed by every message no link of its own named, so an event it starts to listen to is heard only from then on: the import now says
  that, and says when a link sends a new command or takes a field more. A system not listened to before is read from its beginning.

## v0.52.0 — a view's rows keep their names, and a new link says what it leaves out

### Added

- **The import says what a link made later leaves out.** A publisher goes on from where it got to, so an event published for the first
  time, or with a field more, was not sent for what a program had recorded before, and nothing said so. `schema import` now compares
  the edge tables with the file it writes over, and warns of each. Sending the earlier ones is still yours to choose.
- **The import and `schema verify` warn of a refusal nobody outside reads:** a scenario shows the command's own words for a request that
  lacks a needed field, which the gateway refuses first (v0.51.0).

### Changed

- **A field that names a row (`rowKeyField`) must be text**, `string` or `uuid`, alone or with others: the import refuses a number,
  a day or a yes/no, which can be written in more than one way, so one thing could get two rows (schema 6.7.1). dotnetcqrs already does.
- **A view that has rows can't change its key.** The server refuses the new document when it starts or reloads, says which key the
  rows have, and touches nothing: give the view a new name, and it is filled from the events. Before, the old unique index
  stayed beside the new one and refused rows later. A view with no rows takes the new key.

### Fixed

- **A `match` filter finds the rows of a view named by `rowKeyField`.** Its index was kept by stream, so a search missed them.
  `searchindex.Spec` has `RowKey`, which the generator writes; an index filled before is filled again by itself.
- **Two requests under one `Idempotency-Key` at the same moment are answered one after the other.** Before, the key was held against
  another request only once the first was answered, so two different ones could both be applied, and the same one sent twice
  could be answered `200` and `409`. Now the second waits, and gets the first answer, a `422`, or its own decision if the first
  was refused. dotnetcqrs already does this. After a `504` the key is let go before the first request is known to be applied:
  the same request still ends as one, another one does not.
- **An outside call's rule that says `Backfill` and already has a start is refused** when the program starts, saying where it
  starts. Before, the word was ignored and the past was never called. dotnetcqrs refuses it since v0.62.0.

## v0.51.0 — a request its command's document does not describe is refused

### Added

- **The gateway refuses a request its command's document does not describe** (`400`, nothing stored): a field not marked
  `optional` is absent or `null`, or the `idAttribute` field is not the id in the address. Before, a generated decider read
  the missing field as empty and recorded an event with a hole in it, or one naming another stream. It is what the OpenAPI file
  already called required: a field that an accepted scenario leaves out may be left out. It holds for every caller, a superuser too, and is checked after who may send the command and after
  an `Idempotency-Key`'s saved answer. What a reactor, a link or an in-process call out's answer sends is not checked, nor what
  `--cqrsExternalCallerCollection`'s callers send over HTTP (a `cmd/extcaller` signed in any other way is checked).
- `//@request <Command> <JSON>`, written by `schema import`; `h.DeclareCommands(doc)` in a program of your own;
  `gateway.Config.Request` and `authorize.Requests` for a host that wires its own.

### Fixed

- An outside caller's answer (`cmd/extcaller`) for an id holding a `/` or a `?` went to another stream: the id is now escaped.

### Changed

- **Before upgrading,** look for a caller that leaves out a field the document does not call `optional`: mark the field
  `optional`, or send it. JavaScript deciders are checked once imported again; a Go program's as soon as it is upgraded.

## v0.50.0 — a search says when it cannot read a term

### Fixed

- **A read route (`/api/cqrs/rm/{collection}`, its `POST`, `QUERY` and `/live`) reads a term as its column holds it.** `true` or
  `false` for a yes or no, in an address or a body; a day, `2026-12-28`, for all of that day in UTC; a moment as RFC 3339 or
  as a row shows it. Before, `?paid=true` and `?day=2026-12-28` found nothing and said nothing, and `{"paid":true}` was refused.
  `1` and `0` still do, and a whole moment. An empty date finds the rows with none.
- **A caller's subject id of only spaces is not stored** (`--cqrsSubjectField`), in any auth collection: a command took such a
  caller for nobody, and a read rule for somebody with that id. One stored before is refused at its next save, not changed.

### Changed

- A term its column cannot hold (`?paid=yes`, `?cost=two`, `?day=2026-12`) is `400`, naming the term. It was an empty page.
- The OpenAPI file says `true` or `false`, and a day or a moment. A client made from an older one keeps working.

## v0.49.1 — a retry under its key is applied once

### Fixed

- **A command sent again under its `Idempotency-Key` after a `504` could be applied twice.** The first was still in the
  queue, where neither the saved answers nor the log show it, so the retry the reference tells callers to make was a second
  command. The writer now gives the second what the first applied. It was so in every release with command batching, which
  is on by default.
- **A command refused could be applied later,** if the queue could not be marked after its caller was told. It is marked first.
- What is logged of an answer nobody waited for: once, not on every pass while the queue cannot be marked, and by the
  command's kind and id in the queue. v0.49.0 wrote the stream's id and the refusal's words, which can hold personal data.

A correction to v0.49.0's notes: a generated read rule and package `caller` differ in one case. A subject field holding only
spaces is no subject id, but a read rule takes it for one. No sign-in here stores such a value.

## v0.49.0 — one place says who is calling

### Added

- **An `http` function is told its caller's subject id,** `request.auth.subject`: what an owner is compared with in read
  rules and commands. It had only the record's own id, which is another where `--cqrsSubjectField` is named.
- **An answer nobody waits for is logged:** the command, and whether it was applied (and how many events) or refused. Before,
  the caller had a 504 and nothing said what became of the command. `batching.Writer.GiveUp`.
- Package `caller`: the role, the subject id and the actor of a signed-in record, worked out once. The gateway, the policies,
  the read routes and the http functions ask it; a test holds the generated read rules to the same answer.

### Fixed

- **An answer that comes as its caller gives up is given to them,** not dropped for a 504.
- **A command found already applied answers whoever still waits for it,** after a commit that was saved and reported an error.
- A caller whose subject field holds only spaces has no subject id for a policy or a read route either, as for the actor.
- The warning about a row kept under another id advises naming the row by both ids, not by one that somebody else's stream
  could carry too.

## v0.48.0 — one person, one id

### Changed

- **With `--cqrsSubjectField`, a command's `actor` is what that field holds,** as read rules and ownership through a read
  model already were. Before, an owner in an aggregate's own state (`requiredOwnership.stateField`) was compared with the
  record's id, so an owner another program named was refused their own. A caller whose record has no such field, or a blank
  one, is recorded as `<collection>:<record id>` and owns nothing, as in read rules: a bare record id can be chosen by whoever
  registers, and could be somebody's subject. Nothing changes without the flag. In Go, `gateway.Config.SubjectField`.
- **A sign-in passed on by a frontend fills that field with the sign-in server's own id for the person,** not one made here,
  so every program that server signs people in to knows them by the same id. A row v0.47.0 made is put right at the person's
  next call. A subject that is not 1 to 128 letters, digits, dots, dashes and underscores is refused where the field is named.

**Upgrading a program that uses `--cqrsSubjectField`:** new events name a caller by that id, old ones by the record's, and
nothing links them. If a decider of yours compares `command.actor` with something recorded earlier, that no longer matches; nor do
rows owned by a `signin-…` id v0.47.0 gave somebody. An `http` function's `request.auth.id` is still the record's id.

### Fixed

- With command batching (the default), a command could be decided before its caller was waiting for the answer: it was applied,
  and the caller told `504` ten seconds later. The caller now waits before the command is queued
  (`commandqueue.EnqueueCommandAs`).
- A caller known by an id that begins `reactor:`, `extcall:` or `system:` is refused (`403`): the events would have said the
  system did it.

## v0.47.0 — a sign-in passed on by a frontend

### Added

- **`--cqrsSignInIssuer`, `--cqrsSignInAudience`, `--cqrsSignInRole`** (package `signin`): a program takes the access token of an
  OpenID Connect server its deployment names, so a frontend can sign a person in once and act for them in several programs.
  The caller has a lasting id of their own and the one role named; nothing else in the token is read. Without the flags
  nothing changes. `docs/reference/cli.md`, "Signed in elsewhere, passed on by a frontend".

### Fixed

- A followed view (`/live`) opened with `bearer` in small letters did not end when its token did.

### Changed

- `schema openapi` says that the token may be a sign-in server's. It names none: which server is the deployment's to say.

## v0.46.0 — a model's API as OpenAPI

### Added

- **`schema openapi`** writes a model's commands and reads as an OpenAPI 3.1 ("Swagger") document: each command's fields,
  who may send it, its refusals and its examples from the scenarios, and each read model as the JS or the Go target serves
  it. It reads the model alone, changes nothing in it, and names no server. `emschema.OpenAPI` is the same from Go.

### Fixed

- `docs/schema.md` still said a scenario's event data does not fail it; since v0.38.0 it does.

## v0.45.0 — a row named by several fields (schema 6.7.0)

### Added

- **A row named by several fields (schema 6.7.0), JS and Go.** A read model's `rowKeyField` may list fields that name a row
  together, such as a member and a book, so one stream's events never reach another's row. The key is their values joined as
  `edges.JoinTarget` joins them, in the read model's own `idAttribute` field. One field generates what it did.
  - `reactors.ForEach` gains `RowKeyFields`. `scaffold.ReadModel.RowKeyField` is now a `scaffold.RowKey`, a list (in JSON one
    field is still a bare string).

### Fixed

- **A search over personal data is refused beside `rowKeyField`.** The search index is kept by stream, so with many rows on one
  stream each row's entries replaced the last one's, and a search missed rows. dotnetcqrs already refused it.

## v0.44.0 — a stream continued by another, its state brought forward (schema 6.6.0)

### Added

- **A stream may continue another, and bring its state forward (schema 6.6.0 `continues`, `carriesTo`), JS and Go.** The
  first event of a new stream (a year, say) names the one it continues. A decision on it replays both, until the older
  stream is closed: its state is then kept at **sequence 0** of the new one, and a replay starts there. The closed stream
  refuses every command.
  - Only the closing command writes a sequence 0, in the same transaction as its event. It is no event: no projection,
    reactor, poll or catalog sees it. `LoadStream` returns it first (`events.IsCarriedState`).
  - It carries the version of the rules that made it. Under any other version it is ignored and the older stream is
    replayed instead: the same answer, slower.
  - Personal data in it stays sealed as it is in the events.
  - JS: `//@continues`, `//@carriesTo`, `//@stateVersion`. Go: `decider.Decider`'s `Continues`, `CarriesTo`, `StateVersion`.
    `schema import` writes them.
  - `schema verify` runs scenarios over both streams (`stream` on a given event).
- **`decider.Registry.Decide`** returns a `Decision`, appended with `events.Store.AppendDecided`. `DecideWithMeta` still works for
  every decision that needs neither, and refuses the ones that do.

### Changed

- **The event store gains an index** on the stream an event continues, made at start (store version 6).

## v0.43.0 — questions, a command for every matching row, and two likely mistakes named (schema 6.5.0)

### Fixed

- **A live view is no longer cut after five minutes.** The live read routes and the live catalog were under the web server's limit for
  writing an answer, so the first change after that ended the connection, and whoever watched had to connect again.

### Added

- **Two mistakes that every scenario can pass with are named when a document is read** (`schema import`), as warnings:
  - a read model that names no `rowKeyField`, built from an event that carries its id as a field but is recorded under another
    id: the row lands under that other id, and the next such event there takes it over;
  - an automation whose command only starts something another command may have started already: it is then refused, and
    nothing shows it. A scenario that begins with it there, recording or refused, settles it.
- **`newId` on a command's field (schema 6.5.0)** is accepted: the id of something the command makes. What is generated is the same.
- **A call to the outside that is not one web request.** `extcaller.Rule` takes a `Call` function instead of
  `BuildRequest` and `HandleResponse`, with `extcaller.Permanent` for a failure no other try can change;
  `extcaller.InProcess` sends the answers straight to the program's own deciders; and `Host.CallOut` wires both, with
  the outbox and its worker, in one line. `Config.Outbound` is needed only when a rule makes a web request. Rules that
  make web requests behave as before.
- **Questions and richer notes (schema 6.5.0).** A message not worked out yet may stand where an event would, in what
  starts an automation and what a read model is built from. Import leaves out each step an open question starts, builds
  the read model without it, and names both; everything else is generated and verified. An answered question that is still
  waited for, or one naming an event that does not exist, is an error. Questions and notes go into the domain doc.
- **A command for every matching row (schema 6.5.0 `forEach`), JS and Go.** The generated reactor makes a read model's
  rows from the events before the triggering one and sends its command for each that matches. `//@rows <name> <key> on
  <EventTypes...>` gives a hand-written JS reactor the same: its own `project(event)` makes the rows, and it is called as
  `reactTo(event, rows)`. In Go it is `reactors.ForEach`, and
  `reactors.RowReactor` for a hand-written one. Import refuses a read model with personal data, a hand projection or
  `rowsPerListItem`, and a row field that is worked out rather than copied. New: `events.Store.EventsBefore`,
  `decider.Registry.EventsBefore`.
- **A text that must be usable in a web address (schema 6.5.0 `is: webName`, `is: notWebName`), JS and Go,** in a
  refusal or an outcome's condition: 1 to 63 characters, `a`-`z`, `0`-`9` and `-`, no `-` first or last. An unset value is
  neither. Import refuses it on a field that is not a text, and on personal data.
- **Scenarios of kind `automation`** list every command an automation sends, and `schema verify` runs the generated reactor
  against them, JS or Go.
- **An automation may send a command another slice defines** (one a person sends too), when it says nothing else about it: import
  used to refuse the command as declared twice.
- **A hand-written Go hook can refuse its command** (`when: "hand"`, `repeated`): `decider.RefuseFromHook(err)`, as a JS
  hook does by throwing. The sender is told `err`'s message and nothing is recorded; any other panic in a hook still
  goes on. Hooks written before need no change; generate the decider again to use it.
- **`schema verify --release`** also fails while a question is open. Nothing in running code refuses for one.
- **`schema verify --slice <id>` and `--scenario <id>`** run only the slice or scenario they name (its id or exact
  name), against generated or host code, JS or Go. Naming nothing the document has is an error, never a run of nothing.
  `emschema.SelectScenarios` does the same for a caller of `VerifyWith`.
- **`schema link send` and `schema link receive`** test a link between two systems in code only: the messages the
  sender's own code publishes, given to the receiver's own code, with no server or carrier. The file between them is
  the shared `edgeMessage` JSON, which dotnetcqrs reads and writes too (docs/schema.md, "Test a link between two
  systems"). `ScenarioResult` gains `Produced`, `SystemEdges` gains `From`.

## v0.42.0 — a failing reaction holds only its own stream, and streams keep event order

### Changed

- **Reactions bound for one stream run in the order of their events, whichever reactor makes them** (the hub's
  QUESTIONS GO1 (b), the user, 2026-12-22). The engine takes every consumer that sets aside through the log together,
  one event at a time, instead of each to the head in turn. Before, a later reaction could overtake an earlier one
  whose reactor was behind: a revoke reached an entitlement before its grant, was refused, and the grant then applied.
  Each reactor keeps its own name, checkpoint and command ids: nothing is applied again by the upgrade, and a reactor
  behind the others catches up first.
- **While a reaction is retried, only its streams wait** (GP1 (b)). A failing event is written to the event store as a
  retry at its first failure (`events.ReactionRetry`; tables `reaction_retries` and `reaction_retry_holds`, added
  when the store is opened writable), and its reactor goes on. Before, the reactor stopped on it for up to
  `--cqrsReactionRetryFor`, holding back every stream it reacts to. What an event holds is unchanged: the streams of
  its reactions not yet applied, the failed one and those after it in the same event.
- **A reaction waiting behind one being retried goes in the pass that settles it** (GO3), not on a retry gap of its own.
- **A restart no longer starts the retry time again**: it counts from the first failed try, kept in the store.
- A reactor with a reaction being retried is `current`, not `blocked`: it is not stopped. The failure is logged at each
  try, and a letter is written when the retry time is up, as before. `Engine.RunOnce` no longer returns it as an error.
  A retry that cannot be written does stop the reactors, reported `blocked`.
- A retry whose reactor no longer runs is kept as a dead letter once its time is up, so it never holds a stream for ever.
- `consumers.DeadLetterSink` changed, for an embedder with a store of its own: it keeps the retries too
  (`SaveReactionRetry`, `ReactionRetries`, `RetryHoldingBefore`, `SettleReactionRetry`, `KeepReactionRetry`), and no
  longer has `AddDeadLetterHolding`. `*events.Store` satisfies it.

### Known

- A reactor added later starts at the beginning of the log, and the others wait while it catches up.
- What is being retried is shown only in the log: the consumer reads `current`, `deadletter list` does not list it and
  no metric counts it, for up to the retry time.
- Two reactors' reactions to one stream from the same event never wait on each other, as before.
- An event with several reactions is retried whole: one its target refused is sent again, and may be accepted then. Those
  applied are skipped. A generated reactor makes one reaction per event.
- A consumer of your own that fails without `consumers.Hold` names no stream, so nothing waits behind it, and its own
  later events go on; before, it stopped on the event. A Go reactor's `React` that panics is not caught, as before.
- Going back to v0.41.0 with a retry unsettled loses it: that release does not read the table. Let them settle first.

### Notes on v0.41.0, corrected

- The "Not yet released" line under v0.41.0's heading was left in at the tag; v0.41.0 was released with dotnetcqrs
  v0.57.0 on 2026-12-22.
- The hold's known limit is wider than v0.41.0's notes say. A later reaction to a stream is held only once the earlier
  one has failed in this process: whenever the earlier reactor has not yet reached its event (it is behind, still
  retrying an earlier event for up to the retry time; the two events arrive in one pass; or after a restart, since a
  reaction still being retried is known only in memory), the later reaction is not held and may apply first. A letter
  already kept holds always, across restarts too. A reaction waiting behind one still being retried learns that it
  applied on its own retry gap, up to five minutes later, not at once. (The hub's retrospective of 2026-12-22, "the
  dead-letter release".)

### Tests

- `reactors/order_test.go` (commerce's shape: both events in one pass, a reactor retrying an earlier event, a restart)
  and `consumers/reactions_test.go` (only the stream waits, the retry time across a restart, reactors at different
  positions, a gone reactor, an event handed over twice). Each fails with its part taken out.
- A replay of a letter whose consumer runs in the process but keeps no letters to replay (the outbound caller's) is
  left as it was, beside one whose consumer is gone (`adminapi/deadletter_reactor_test.go`); fails with that half
  taken out.

## v0.41.0 — a reaction that keeps failing is kept as a dead letter, and its reactor goes on; a later reaction to its stream waits behind it

Not yet released: dotnetcqrs builds the same (the hub's QUESTIONS GM4 and GM5), and the two are released together.

### Changed

- **A reactor no longer stops on a reaction it cannot apply** (the hub's QUESTIONS GM1, answered 2026-12-22). Since
  v0.40.0 a reaction that failed for any reason but its target's refusal was retried every pass, and every later event
  of that reactor waited behind it, so a failure no retry could mend (an erased data subject) stopped it for good. Now
  the engine retries such an event with growing gaps (1s, doubling, to 5 minutes) for `Engine.RetryFor`
  (`--cqrsReactionRetryFor`, an hour by default), then keeps it as a dead letter, says so at WARN, and the reactor goes on
  to the next event. A failure that says it is permanent (`consumers.IsPermanent`: an error with `Permanent() bool`
  answering true, as `kms.SubjectErasedError` now does) is kept at once. Go reactors and JS reactors alike
  (`consumers.SetsAside`); projections never: a read model that skipped an event would be wrong for good, so a
  projection still blocks and retries every pass. A refusal is still logged and passed, as before.
- **The retry time counts from the first failed try this process saw**, never from the event's age: an old event
  failing after an outage is retried for the full time. A restart starts the time again, so an event can wait longer
  than `RetryFor` across restarts, never shorter. The passes between tries skip the reactor (still blocked); nothing
  sleeps.
- **A reactor's dead letter is replayed through the reactor.** `deadletter retry`, `POST
  /api/cqrs/deadletters/{id}/retry` and the dashboard hand a `reactor:` or `fn-reactor:` letter to the engine's
  consumer of that name (`consumers.Engine.Redeliver`); an effect function's (`fn:`) still goes through the function
  runtime. Applied, already applied or refused resolves it; still failing records an attempt and keeps it. Replay the
  oldest first. A JS reactor's own dead letters (a `reactTo` that threw), which no retry could reach before (the
  runtime looked for a function of that name), are replayed the same way. The CLI runs outside the server, where no
  reactor runs: it leaves a reactor's letter as it was and says so; replay it from the dashboard or the admin API. A
  letter nothing in the process can replay (its consumer is gone, or keeps no letters to replay) is left as it was by
  all three, its own cause and attempts kept, and answered `notReplayed`.
- **A JS reactor whose own `reactTo` throws is still kept at once**, not retried: a retry would repeat any outside call
  it made, and `$http` is never retried. It is now said at WARN. What it dispatches goes back to the engine like a Go
  reactor's. Replaying its letter while it still throws now keeps the one letter and counts the attempt
  (`consumers.Redelivering`); before this, the runtime wrote a second letter and the replay counted as done.
- An embedder of the engine sets `engine.DeadLetters` (the event store) for this; without it a failing reaction is
  retried every pass, for ever, as in v0.40.x. The wiring `schema import` prints for a Go embedder says so.
- **A later reaction to a stream with a dead letter waits behind it** (the hub's QUESTIONS GM4 (b), the user,
  2026-12-22). A reactor's dead letter records the streams its reactions not yet applied were bound for
  (`events.DeadLetter.Holds`; table `dead_letter_holds`, added when the store is opened writable). A later reaction in
  the same server to one of those streams, from any reactor, is kept as a dead letter at once behind it, naming it
  ("waits behind dead letter #N"), and holds the stream in turn; that reactor's reactions to other streams go on. One
  whose stream has an earlier reaction still being retried waits with it: blocked, counting no attempts and starting no
  retry time of its own; it applies once the earlier one applies, or is kept behind it once that one is kept.
  Reactions from the same event never wait on each other. A refusal, "does not exist" included, is still logged and
  passed: it keeps no letter and holds nothing.
- **Replay goes in order.** Replaying a reaction's letter while an earlier letter holding its stream is still pending
  is refused, and the answer names the one to replay or dismiss first; `retry all` replays by event position, so one
  pass recovers both once the cause is mended. `deadletter list` shows what each letter holds.
- A reactor consumer of your own (not `reactors.AsConsumer`) asks `consumers.Held` before each reaction and wraps a
  failure in `consumers.Hold` with the streams not yet applied, as `reactors.Dispatch` does; without them its letters
  hold nothing and its reactions never wait.

### Known

- A letter that names no stream holds nothing back: an effect function's (`fn:`), an outbound call's (`extcall:`), a JS
  reactor's whose own `reactTo` threw (it named no reactions), and every letter written before v0.41.0.
- Holds are kept in one server's store. A reaction in another system to a stream of the same name is not held.
- A later reaction is held only once the earlier one has failed. In a pass where a later reactor runs before the
  earlier one has first failed (in the pass the two events arrive, or after a restart, since a reaction still being
  retried is known only in memory), the later reaction to that stream is not held and may apply first. A letter
  already kept holds always, across restarts too.
- A reactor waiting or retrying reports `blocked` in the consumer status, as before; `/readyz` counts only read
  models, so neither changes readiness.
- A reaction that copies a stored event's sealed personal data needs no key, so it is applied even when the subject
  has been erased since (what it copies cannot be read). Only a reaction carrying fresh personal data for an erased
  subject fails, and that is the one now kept at once.

### Tests

- `consumers/setaside_test.go`: retried with growing gaps then kept, the time counted from the first try not the
  event's age, a permanent failure kept at once, a projection never set aside, no dead-letter store retries every pass,
  a dead letter that cannot be written keeps the event retried, replay through the consumer. Each failed with its part
  of the change removed.
- `functions/reactor_setsaside_test.go`: a JS reactor that throws is kept at once and said at WARN; its replay while
  still throwing keeps one letter, and applies once mended. Each failed with its part removed.
- `consumers/holds_test.go`: a later reaction to a stream with a letter kept behind it, naming it, while another stream's
  and the same event's apply; a replay out of order refused, then applied once the letter ahead resolves; waiting
  behind a reaction still being retried, then applied when it is mended, or kept behind it once it is kept (no
  attempts counted); waiting starts no retry time; after a restart the hold is read from the store, and a dismissal
  from another process lifts it. `reactors/holds_test.go`: only the streams not yet applied are held; a refusal keeps
  no letter and holds nothing. `functions/reactor_setsaside_test.go`: the same for a JS reactor's refused reaction.
  `events/deadletter_holds_test.go`: the store's holds; a store from before v0.41.0 lists its letters read-only and
  gains the table when opened writable. Each failed with its part of the change removed (holds only in memory,
  resolved letters still holding, the same event waiting, every target held, replay not held to order, waiting
  starting its own hour, a refusal holding its stream, the old store read-only).
- `smoke/reaction_holds_test.go`, on a running server: a JS reactor's reaction that cannot apply is kept after
  `--cqrsReactionRetryFor` holding its stream, a later reaction to it kept behind, another stream's applied, a replay
  out of order refused, and `retry all` after the mend applying both in order. It fails with `Engine.DeadLetters`
  unwired in the host (nothing is kept) and with the hold check removed.
- `adminapi/deadletter_reactor_test.go`: a reactor's letter replayed through the engine, with no function runtime.
- `scaffold/refusals_pii_go_test.go`: a reaction for an erased subject, through the generated protector and the real
  registry, is kept as a dead letter at once and the next reaction applied.

## v0.40.1 — the decode check before the refusal rules takes sealed personal data

### Fixed

- **v0.40.0's decode check refused personal data that arrives sealed. Do not use v0.40.0.** The check typed each field
  as plain text, where the command's own decode types a personal-data field `pii.Value[T]`. So every command sealed at
  intake (command batching seals each payload, and is on by default) whose command has a refusal rule was refused
  ("cannot unmarshal object into Go struct field .email of type string"), and a reaction carrying a stored event's
  sealed data was dropped at INFO. The check now types each field as the command's own decode does. Found by the
  hub's retrospective of v0.40.0, before any host used it; no test had personal data and a rule together, and
  `scaffold/refusals_pii_go_test.go` now does (a plain and a sealed command taken, a reaction carrying sealed data
  applied, a malformed command answered with its decode error). Checked on four real models with `schema verify --lang
  go`: every scenario passes.
- **docs/go-guide.md** says what v0.40.0 retries.

### Known

- Since v0.40.0 a reaction whose target cannot store personal data for its subject (the subject erased; its subject
  field empty; a value sealed under another subject) is retried every pass, so that reactor stops on it: such a failure
  is not the target's refusal, and no person can mend an erased subject. v0.39.0 logged it and moved on. Which it
  should be is the hub's open QUESTIONS GM1.

## v0.40.0 — a reaction that fails for any reason but a refusal is retried; the generated refusal rules answer a command's decode error first

### Fixed

- **A reaction whose command fails for any reason but the target's refusal is retried, not dropped.** `reactors.Dispatch`
  logged at INFO and moved past every failure but a write clash or an unknown aggregate, so a target stream that
  failed to load or fold, a decide that reached no verdict (`decider.ErrDecideFault`) or an append that failed lost
  the reaction while the checkpoint advanced. Now only the target's own verdict (`decider.IsRejection`: a refusal,
  "already exists" on a redelivery, an unknown command) is logged and passed; any other failure warns ("reaction
  failed and is retried: not a refusal") and returns its error, so the event is retried whole next pass, as a write
  clash is. A stream that can never be folded stops that reactor, loudly, until a person mends it. A `Dispatcher` of
  your own must mark its refusals with `decider.RejectionError`, as the registry does: a plain error is now retried.
  Why: a reaction lost after payment leaves a payment neither delivered nor held (the hub's QUESTIONS GG1, option (1),
  the user, 2026-12-20).
- **The generated Go refusal rules answer a command's decode error first.** `refusalPayload` dropped its decode error,
  so a malformed command, or a field of the wrong type, met the refusal rules on an empty map and could be refused
  for a rule it did not break. The generated case now returns the decode error before any rule, checking each field
  against the command's own fields' types; an empty payload is still no fields. Regenerate to pick it up (the hub's
  QUESTIONS GG2, option (1)).

## v0.39.0 — a link carries the sender's stream position and a target id may join several fields; verify warns again for an event no outcome names; the schema version is read from its copy (schema 6.4.2)

### Added

- **A link carries the sender's stream position, and a target id may join several fields** (eventmodelschema 6.4.2,
  coordinating document 0.4.0). `edges.Message` gains `Sequence`, the source event's position in its own stream
  (`events.Event.Sequence`, never the store's `Position`); `edges.Publish` fills it. `edges.In` gains
  `TargetFields` (a target id of several fields, joined by `edges.JoinTarget`: each value with `%` and `:` escaped,
  joined by `:`) and `Derived` (a command field that takes the target id the edge makes, or the sequence).
  `Translate` returns `edges.ErrNoSequence` for a message without a sequence on an edge deriving one, so the command
  is never sent without it. `schema import --architecture` translates both, runs examples that give a `sequence`,
  and refuses a derived field the command lacks, of the wrong type, or mapped as well. Additive: an edge that uses
  neither is generated exactly as before (a test holds it), and `TargetField` stays, so tables generated by an older
  release still compile. Why: a backend's statement of a plan's use is kept per plan, dimension and month, and only a
  newer statement replaces an older one; the sender's model could make neither the number nor the one id (the hub's
  QUESTIONS GI1, the framework chosen by the user, 2026-12-22). A carrier must treat `ErrNoSequence` as a dead letter,
  not a drop: pocketcqrs-extensions' ingest does from its next release.

### Fixed

- **Verify warns again for an event no declared outcome names.** Declared outcomes are the only way the generated code
  records an event, so a command whose outcomes name only some of its events never records the rest. v0.37.0 warned
  for every command that may record several events; v0.38.0 warned only when a command declared no outcomes, so a
  partial set passed in silence (the payments scratch model with two outcomes removed passed 77 of 77). `schema
  import` and `schema verify` now say "command X declares outcomes, but none names Y: the generated code never
  records it". (Hub LATER, "Verify warns again for an event no declared outcome names".)

### Changed

- **Schema 6.4.2 vendored**: coordinating document 0.4.0 (above), and the order example's place-order scenario no
  longer names an `orderId` its command does not carry. `emschema.SchemaVersion` reads 6.4.2 from the copy.
- **`emschema.SchemaVersion` is read from the embedded schema copy's own default**, not written as a constant kept
  equal by a test. A bump of the copy moves it: the constant stayed behind its copy twice (6.2.0 under 6.3.0, 6.4.0
  under 6.4.1). It is a `var` now; nothing in this module used it as a constant. (Hub LATER, "pocketcqrs, from its
  v0.38.0 retrospective", change 2.)
- **The dashboard's live trigger has one home**, package `pocketcqrs-dashboard/live`, which the dashboard and the
  smoke suite both import; the smoke suite's copy could drift. (The same row, change 1's construction.)

### Tests

- **emschema's tests look a scenario's result up through `resultOf`, which fails when the scenario did not run.** A
  missing result read as the zero value, not passed, so a test expecting a refusal passed having checked nothing; a
  lookup of an id no scenario has now fails ("the scenario "wrongx" was not run (ran: ...)", planted). It replaces the
  per-test checks 009e3f6 added. (The same row, change 5.)
- **The lost-answer test checks the save too**: once answers can be saved again, the answer read from the log is
  saved, and the next retry is answered from it (dropping that save fails the test, planted). (The same row, change 6.)
- **The tests that build a generated module fetch what the module cache lacks.** scaffold's Go tests and the smoke
  suite's Go consumer ran `go mod tidy` with module lookup turned off (`GOPROXY=off`), so they passed only where the
  cache already held every module the generated code needs. From empty module and build caches (Go 1.25.5, as CI
  runs), `TestGeneratedWiringCompiles` and `TestGoConsumerOutsideTheRepository` failed ("module lookup disabled by
  GOPROXY=off") and now pass. pocketcqrs itself still comes from the checkout, through each module's `replace`; what
  these tests no longer show is that a generated module needs nothing the module cache lacks. `gofmt` drift in
  `scaffold/outcomes.go` and `emschema/outcomes_test.go` is fixed too. GitHub's CI has failed every push since
  2026-10-17; this is the cause reproduced, not shown to be the only one. Nothing outside these tests ran `go mod tidy`
  offline (checked 2026-12-20 across the consumers we build), so no build relies on it, and the property is given up.

### Docs

- **v0.38.0's entry below corrected after its tag**: it said the vendored schema was 6.4.0 and called differing
  example data a note, where the release vendors 6.4.1 and fails a scenario on it; "every model in the estate" now
  names the documents checked and the two releases compared. `docs/schema.md` likewise (schema 6.4.1; Go leaves a state field no event has set
  out of its event).

## v0.38.0 — verify checks a scenario's event data and keeps each view event on its own stream; Go leaves an unset field out; the external caller takes its engine, starts at the log's end and gives up to the owner; a keyed command whose answer was lost is answered from the log; an outcome copies a state or command field (schema 6.4.1)

### Changed

- **A view scenario's given events each keep their own stream (breaking for a read model that passed only because of
  it).** A given event's stream is its aggregate's id field in its data (an event's own `idAttribute` field, else one an
  event or command of the same aggregate marks); before, it was the read model's own key, so stream and row key were
  always equal and a read model keyed by stream, that needed a `rowKeyField`, passed. A read model names the field its
  rows are keyed by with `rowKeyField` (both targets key by it); without one, rows are keyed by the stream on both, and
  verify now fails a scenario that expects otherwise. Every model document checked verifies the same on v0.37.0 and
  v0.38.0 (23 documents with scenarios on JS, 21 of them on Go too; the two using schema 6.4.0's copies only on
  v0.38.0, as v0.37.0 cannot read them).
  (Hub NEEDS, "pocketcqrs's Go projections key every row by its stream"; LATER, "a Go read model keyed by the field it
  names".)
- **Verify fails a scenario whose example data the generated code does not write (breaking for a model that passed
  with a note).** Each field a scenario's event names must equal what the code wrote; a field named `null` must be unset
  (left out, or null); a field it does not name is not compared. Before, only the event types were the assertion and
  differing data was a note, so a model missing an outcome's copy still passed (the payments scratch model with all 66
  copies removed: 85 of 85, with 31 notes). Every model document checked verifies the same on v0.37.0 and v0.38.0
  (23 documents with scenarios on JS, 21 of them on Go too; none drew a "differs" note on v0.37.0), save eventmodelschema 6.4.0's own examples, fixed
  in 6.4.1. A build that grepped for the note can drop the grep. (Hub LATER, "a
  command scenario whose event data differs fails verify".)
- **A field nobody gave stays out of a Go event, as on JS (breaking for code that reads a Go event's data as a map,
  or expects a zero value).** A command field left out, an outcome's copy of a state field no event has set, and a copy
  of a command field not given are no longer written as their zero value (a date as `null`); given empty, a value is
  kept. A Go fold now leaves a field the event does not carry as it was, as the JS fold (`Object.assign`) does; before,
  it reset it to zero. Events already stored carry every field, so they fold as before. An event that carries personal
  data still writes every declared field: its payload is typed for encryption (hub NEEDS). (Hub NEEDS, "writes a
  missing optional field as its zero value"; LATER, the Go generator omits an absent optional field.)
- **A new rule starts after the events already in the log (breaking: `extcaller.Config.Engine` is
  required).** The first time `extcaller.New` sees a rule it records the rule's
  start in the outbox file: the log's head for a consumer that has never run, the consumer's own checkpoint for one
  that has (so an upgrade still makes every call it had not made, and a rule added beside running ones starts where
  they are). Before, a new caller replayed history into outside calls (an old charge taken again, an old refund made
  again). `Rule.Backfill` opts a rule into the history, on a consumer of its own that has never run (`New` refuses it on
  one that has: the engine never goes back below a checkpoint). Where the log ends and where the consumer is are read
  from `Config.Engine`, the engine it is registered with (new `consumers.Engine.Head`), so a store the engine does not
  save to, which would read 0 and skip a backlog, cannot be passed. `cmd/extcaller` builds its engine first.
- **An entry's new state is saved before its follow-ups are dispatched.** Once a call is answered or given up, the
  outbox entry is saved as called before the first command goes, so a kill in between never calls out again or tells
  the owner both outcomes. A kill between the call and that save still calls again: a call that must not happen twice
  sends the outside system a key derived from the event's id.
- **A keyed command whose answer was lost is answered from the log.** Every event a request with an Idempotency-Key
  appends carries the request's `idempotency.LogID` (a hash of the key and the request, never the key) in its metadata,
  in the append's own transaction, on the direct and the batching path. When no answer was saved (the backend died
  between the append and the save, or the caller was killed while waiting and the save was cancelled), the retry finds
  those events (`events.Store.EventsWithIdempotencyID`, a read of that one stream) and gets the first 200 verbatim.
  Before, it was decided again and refused (`already-exists`), and the outside caller dead-lettered an event whose
  command was done: the outbox kill smoke test failed this way in 2 of 7 runs on v0.37.0. The gateway also saves the
  answer with a context the caller's end does not cancel. `TestContractAnswersFromTheLogWhenTheAnswerWasLost` and its
  batching twin lose the save after the append every run, and fail on v0.37.0's code every run. A request that appended
  nothing leaves nothing to find and is decided again, which cannot double what was recorded. (Venture-overview hub
  LATER, "the outbound caller, what ec1858a left".)

### Added

- **`Rule.GiveUp`**: a call that will not be made (the attempts spent, the host not allowed, the request
  unbuildable) becomes commands for the rule's owner, dispatched like any follow-up with their own idempotency keys,
  after the dead letter is written. `GiveUpReason` says where it stopped, why, how many calls were tried, and whether
  the outcome is unknown (a call reached, or may have reached, the outside system). Not asked when the answer was
  handled or a follow-up refused. (Hub LATER, "A page asked for whose page maker cannot be reached stays Asked".)
- **A `RetryableError` from `HandleResponse`** has the call made again after the backoff (a 5xx, a 429), then
  `GiveUp` once the attempts are spent. Opt-in per rule: a rule that turns a failure status into its own command
  keeps doing so. A 5xx may mean the call was done, so such a rule sends an idempotency key derived from the event.
  (Hub LATER, "retrying a 5xx answer".)
- **An outcome's `set` may copy a field (schema 6.4.0).** Besides a literal, a `set` value may be
  `{"state": name}`, the aggregate's field as folded before the command, or `{"command": name}`, the command's
  field under the event's own name for it. Both generated deciders copy it (JS from `state`/`command.payload`,
  Go from the typed `State` and the payload), so a value the stream already holds reaches an event without a
  hand-written hook. The import refuses a copy of a field the aggregate's events or the command do not carry, of
  another type than the event field, or of personal data at either end. Verify's report of differing example data
  (a failure from this release, above) names the copies. Schema 6.4.0 brought the copies; the vendored schema is
  6.4.1 (Fixed, below). (Hub QUESTIONS GD1.)

### Fixed

- **An export declares eventmodelschema 6.4.1, the vendored copy's own default.** `emschema.SchemaVersion` had stayed
  behind its copy before (6.2.0 against 6.3.0); `TestSchemaVersionIsTheCopysDefault` now fails when a bump moves the copy
  and not the mark. The note on a document declaring another version compares major and minor only, so a 6.4.0 document
  is not noted: a patch changes no shape. (Hub LATER, "`emschema.SchemaVersion` constant said 6.2.0".)
- **Verify no longer warns that a command with declared outcomes "needs an outcome rule written in decide()".**
  Its outcomes already choose among its events; only a command that may record several events and declares no
  outcomes leaves a rule to write. (Hub LATER, the payments scratch model's six false warnings.)

## v0.37.0 — the catalog followed live; the dashboard reads only when the engine moves

### Added

- **`GET /api/cqrs/catalog/live`**: the catalog as server-sent events, at once and again whenever the engine's
  progress changes; an unchanged catalog is not sent again. `consumers.Engine.WatchProgress` tells a watcher (coalesced,
  never blocking the engine) when a consumer's checkpoint, the head it saw, or its blocked state changes.

### Changed

- **The ops dashboard's live panels** (overview, checkpoints) read their fragment when the engine moves, not every 2
  seconds: the page follows the dashboard's `GET /live/catalog`, which relays the backend's catalog live route, and
  each push fires `changed` on the body (`hx-trigger="changed from:body"`). Reading on a timer was polling
  (venture-overview hub QUESTIONS CZ item 4; cqrs-skills `cqrs-patterns` rule 11). The `live.mjs` browser probe now
  checks that nothing is read in five quiet seconds and that a command's move is pushed and read.

## v0.36.0 — the QUERY method on read routes and their live streams

### Added

- **`QUERY /api/cqrs/rm/{collection}`** and **`QUERY /api/cqrs/rm/{collection}/live`** (the HTTP QUERY method, IETF
  httpbis draft: safe and idempotent, the terms in the body; the user's suggestion, venture-overview hub QUESTIONS
  DC1). The read answers as the POST does; the live route opens the same stream as its GET, its terms read once from
  a JSON object body. A search by a personal field (an address) can now be followed by subscription without its term
  in a URL (Q1), where before a caller had to read again on a timer. `queryroute.MethodQuery` names the method.

### Fixed

- With `Config.RefusePersonalTermsInURL` on, the GET live route now refuses a personal term in its query string as
  the GET read route does (`400`, naming POST and QUERY). Before, the live route was not checked (its test recorded it
  as "unaffected": it had no way to take terms in a body).

## v0.35.0 — a read model anyone may read (schema 6.3.0)

### Added

- Schema 6.3.0's `public`: a read model that says `"public": true` is readable by anyone, signed in or not. The JS
  target generates `//@rule <collection> public`; the Go target's read route (`queryroute.Spec.Public`) and its live
  route need no sign-in. A read model saying nothing keeps the signed-in default, so a page meant to be public says
  so in its document and regenerating keeps it (a feedback demo's results page turned signed-in-only when v0.34.0
  regenerated it).
- Refused, never opened: `schema import` refuses a public read model with a `pii` field or with `requiredRole` or
  `selfAccess`; `queryroute.Register` refuses a public spec with personal data or an access rule.
- The vendored EventModel schema is 6.3.0.

## v0.34.0 — a system's edges from several coordinating documents

### Added

- `schema import --architecture` is repeatable: a system linked in several coordinating documents (views) gets its
  edges from all of them (`emschema.EdgesForViews`): the edges in, the events published, their fields together, and
  every example. `--system` is given once for all, once per document in order, or left out, when the system in each
  view is the one that is this document (by its release's id, or its path). Two views giving one edge id different
  ends or translations are refused, naming the edge and both views, as eventmodelschema's checker refuses them. The
  single-view form is unchanged, except that `--system` may now be left out.

## v0.33.1 — a listed event is published whatever view the build is given

### Fixed

- With `--architecture`, a public event whose marker lists its fields (schema 6.2.0) was published only when an
  edge in that coordinating document started from it, so a system built with one view did not publish an event
  another view links. Now every such event is in `EdgesOut`, with exactly its listed fields, as it is with no
  coordinating document: the system's own document says what leaves it. An event with no list is still published
  only for the edges here.

## v0.33.0 — a message names its sender by its document id; a sender publishes from its own document alone

Reads coordinating document 0.3.1 (eventmodelschema `v6.2.1`).

### Changed (on the wire)

- **An edge message's `system` is the sending system's document id**, never the name a coordinating document
  gives it. `EdgesOut[].System` and the generated `EdgesSystem` are the document's `id`, and `EdgesIn[].FromSystem`
  is the sender's document id, read from its document (named by path) or its release (named by release). Nothing
  changes where a view names each system by its document id. Where it does not, regenerate both ends and deploy
  them together: a carrier that names anything by the sender (`federation` names the sender's stream by
  `EdgesSystem`) follows the new name, so drain the old stream first or let nothing be in flight.
- An edge from a placeholder is refused when generating its receiver: a placeholder has no document, so no id its
  messages would carry.

### Added

- **A sender publishes from its own document alone.** `schema import --lang go` with no `--architecture` writes
  `edges.go` when some public event's marker lists its fields (schema 6.2.0): `EdgesOut` with exactly those, and no
  edges in. An event whose marker lists nothing publishes nothing without a coordinating document. A listed
  personal field is refused. `emschema.PublishedEdges` is the same, for a program of its own.
- **A system named by release** (coordinating document 0.3.0) generates: `--system` may name a system the view names
  by release, and the document given must be the one whose `id` the release names.

## v0.32.0 — schema 6.2.0: a scenario accepted with nothing recorded, expects, and the fields a public event publishes

Reads eventmodelschema 6.2.0 documents (`v6.2.0`). Additive.

### Added

- **A scenario accepted with nothing recorded.** A `stateChange` scenario's `then.events` may be empty: verify passes it
  ("accepted, nothing recorded") only when the command is accepted and records no events, through the generated JS and
  the generated Go, so a forgotten event or a refusal fails it. A `then` with no `events` at all is refused rather than
  read as an empty list. The gateway's probe now also checks that such a command leaves a stream that did not exist
  still absent.
- **`expects`**, what a system relies on from others, is read (every key of it, in a single or a split document) and
  generates nothing: an expected event is never this system's own. Lint refuses `expects` naming the document's own id.
- **A public event's marker may list the fields it publishes.** With a coordinating document, `EdgesOut` publishes those
  fields, and an edge reading a field the marker does not list is refused, as is a personal field in the list. Without a
  list, what is published is what this document's edges map, as before. A command's marker takes no list (refused).
  Lint refuses a listed field the event does not declare.

## v0.31.1 — an outcome may set a field on an event carrying personal data (Go)

### Fixed

- **A Go decider whose outcome sets a field on an event carrying personal data no longer fails** with "pii: refusing
  to marshal an unencrypted value" (L-008, found in landing-pages 2026-11-08). The generated code built that event by
  marshalling the payload itself, fresh personal data included; it now builds it as a single-event command does: its
  named payload type, each sealed value resolved from the command, returned as a typed `Payload` for the generated
  Protector to encrypt before append. The outcome's set values go on top as before. A test generating such a domain
  failed first ("refusing to marshal") and now passes; landing-pages' personal-data model with a `status` field set by an
  outcome on `capture-contact-slice` verifies with `--lang go` (37 scenarios). The JS target was not affected.

## v0.31.0 — the command gateway meets the gateway HTTP contract v0.1

The command gateway's answers are now the command gateway HTTP contract v0.1 (platform/cqrs-runtime-contract
`GATEWAY-HTTP-CONTRACT.md`, the user's decision 2026-11-21), the same shape dotnetcqrs answers. Its conformance probe is
`gateway/contract_test.go`: one case per status this stack can reach.

### Changed

- **Every answer but a `200` the gateway makes is an RFC 9457 problem body** (`Content-Type: application/problem+json`, with `status`,
  `title` and `detail`), replacing PocketBase's `{data, message, status}` on the `400`, `401` and `404` and the
  gateway's own `{error[, hint]}` on the rest. `hint`, and `depth` on a full queue, stay as extra members. **A caller
  that read `message` or `error` from a command's answer must read `detail`** (or, for a refusal, `reason`).
- **A decider's refusal is in `detail` verbatim.** PocketBase used to sentence-case it (`entitlement does not exist`
  reached the caller as `Entitlement does not exist.`); the gateway no longer goes through PocketBase's error helpers.
- **The two generated refusals carry `reason`**: `does-not-exist` and `already-exists`, beside `detail`. The gateway
  recognises the whole message the generators write (`<aggregate in words> does not exist` / `already exists`), so
  deciders generated before this release get it without being generated again; the generated code is unchanged. The
  words now come from one place, `decider.AggregateWords`, `decider.DoesNotExistMessage` and
  `decider.AlreadyExistsMessage`, which the generators and the gateway both use. A Go decider can give any refusal its
  own reason with `decider.Refuse(reason, message)`.
- **No events is `{"events": []}`**, never `{"events": null}`. (A `200` recorded under a key by the previous release can still replay its `null` until
  that record is pruned.)
- **Only a `200` is replayed under an `Idempotency-Key`.** A `409` was saved and replayed for 24 hours, so a command
  that lost a race kept losing it on every retry under the same key; it is now decided again. A `409` record saved by an
  older gateway is not replayed either, and the `200` that follows replaces it.
- **Idempotency records are kept 7 days** (they were 24 hours): a payment processor redelivers for days. The new flag
  `--cqrsIdempotencyRetention` (default `168h`) sets it; a shorter value is logged as a warning.
- **A dependency failure before the decision is a `503` with `Retry-After`, not a `500`**: the stream failing to load
  (read or upcast, `decider.LoadError`), the system mode unreadable, the `Authorize` hook failing, the idempotency
  record unreadable. A failure after the decision (folding, the append) stays `500`: it may or may not have applied.
- **Every `503` carries `Retry-After: 1`**, maintenance mode and a read-only secondary included.
- **An `Idempotency-Key` over 200 characters is a `400`.**
- Not changed: what PocketBase's own middleware answers before the gateway runs (a body over its size limit, its
  rate limiter, a recovered panic) keeps PocketBase's shape.

### Added

- **`CQRS_REFUSE_PERSONAL_TERMS_IN_URL=1`** (or `true`) turns `queryroute.Config.RefusePersonalTermsInURL` on for
  every read model `queryroute.Register` serves. A generated host builds `queryroute.Config` in generated code, so this
  is how a deployment switches it on (dotnetcqrs reads `Cqrs:RefusePersonalTermsInUrl` from configuration the same
  way). Unset, or any other value, leaves the host's own setting.

## v0.30.0 — a read-model query can be a POST, so a personal search is never in a URL

### Added

- **`POST /api/cqrs/rm/{collection}`** beside each read model's GET (hub QUESTIONS Q1, decided 2026-11-21): the
  GET's query terms as a JSON object body, `{"email":"a@b.example","perPage":20}`, each value a string or a number,
  one per term, at most 64 KiB. It answers exactly what the GET answers (the same access rules, self-access, paging,
  reveals, errors and body): both go through one function. A body that is not a JSON object, or a value that is a
  list, an object, a boolean or null, is a `400`; an empty body is no terms; over the cap is a `413`. A search by a
  personal field (an email, an address) sent this way never sits in a URL, where access logs, proxies and browser
  history keep it.
- **`queryroute.Config.RefusePersonalTermsInURL`**, off by default: a GET whose query string searches a personal
  `match` filter is a `400` telling the caller to use POST. It will be turned on once callers have moved; until then
  such a GET still works. The live route (`/live`, GET only) is not affected.

## v0.29.0 — a consumer that only reads the log saves its position once per batch

### Changed

- **A consumer that is neither a committer nor an effect saves its checkpoint once per batch** (the engine polls 100
  events at a time), not once per event: a search index, the key destroyer, the cache evictor, a plain projection,
  federation's publisher. Each is idempotent by contract (`Consumer.Apply`), so a crash replays at most one batch into
  it. A failure part way through a batch saves the position before the failing event, and a stop the position reached.
  An effect (a reactor, an event function, the external caller, the retention governor) still saves once per event,
  since a replay would act again, and a committer (a projection writing its rows and position in one transaction) is
  unchanged. Found by the landing-pages kill test on n2 (hub NEEDS, 2026-11-19): `events.db` syncs every commit, and
  on a disk taking 46 ms a sync, a burst of 150 sign-ups left personal data's read models 30 to 40 s behind, one
  consumer's checkpoint after another; with this change about 2 s.

## v0.28.0 — a system's edges, generated from a coordinating document

### Added

- **`schema import --architecture <coordinating document> --system <id>`** (Go target; the edges addendum, hub
  QUESTIONS L17). It writes `edges.go` into the wiring package: `EdgesIn`, the internal edges into this system, and
  `EdgesOut`, the public events it publishes for edges out of it, each with only the fields some edge maps. It runs
  each edge's `examples` (architecture schema 0.2.0) and refuses the import if one fails. Refused: a document that is
  not the system's, an edge's event or command that is not public, a target id of several fields, a personal field on
  an edge.
- **Package `edges`**: what the tables mean, with no carrier in it. `edges.Message` is the architecture schema's
  `edgeMessage` (the source event's id, system, event, public version and the mapped fields); `Publish` makes one of
  an event, `In.Translate` the command it becomes (to the stream its target field names), `ErrNoTarget` when it has
  none.

## v0.27.0 — eventmodelschema 6.1.0: a command another system sends needs no screen

### Changed

- **A `stateChange` slice may name neither a screen nor an ingress** when its command is `public` (hub QUESTIONS
  L14): another of your systems sends it, over a coordinating document's internal edge. Its command is generated as
  any other's, and the report names it as sent by another system. Before, it had to sit on a screen, as if a person
  sent it. Neither, with a command that is not public, is refused ("nothing starts it"); both are refused, as before.
- The vendored schema is eventmodelschema 6.1.0; an export declares 6.1.0.

## v0.26.0 — several commands may begin a stream

### Changed

- **More than one command may be a stream's create** (hub QUESTIONS L16). Each is refused as "already exists" once any
  event is on the stream, so whichever comes first begins it and the others are refused. The scaffold refused a domain
  with two creates ("a stream has one beginning"); it no longer does.
- **An effect's answer and give-up both begin the stream**, guarded alike, so a call has exactly one outcome: a give-up
  after an answer, or an answer after a give-up, is refused. In v0.25.0 the give-up was unguarded, so one arriving after
  an answer was still recorded.

## v0.25.0 — eventmodelschema 6.0.0: the boundary parts are read

### Changed (breaking)

- **eventmodelschema 6.0.0**: a document names messages, never their sources. Gone from the schema: an ingress's
  `verification` and `deliveryIdField`, `schedule`, `delay.cancelledByEventIds` and scenario `elapsed` (a document
  using them is refused by the schema check, as any invalid document is). New: `outputs`, and
  `requiredOwnership.message` with `via`.

### Added

- **Import reads the boundary parts that remain, and generates only their model.** A `stateChange` slice started by
  an ingress generates its command. An automation with a delay generates its command, and one with an effect its
  answer and give-up commands, but neither a reactor: firing them is their source's (surface tooling). An output
  generates nothing; its fields must be on its trigger events. The report names each. They were refused before.
- An effect's give-up command routes by the slice's `targetIdField` too, and must be on the answer's aggregate.

## v0.24.0 — an automation's copied fields must fit its command

### Changed

- **Import refuses an automation whose trigger and command declare one field name with different types** (or one a
  list and the other not). The reactor copies the trigger's fields into the command by name, so a mismatch reaches the
  decider as the wrong type, and no scenario can show it: none crosses from the trigger to the command. Found in a
  real model: a payment's `paidUntil` was a date string, the entitlement's a `yyyymmdd` integer. Fields only one side
  declares are not compared.

## v0.23.0 — an automation's command goes where the model says

### Changed (breaking)

- **eventmodelschema 5.0.0: `targetIdField`.** Every automation started by an event names the trigger's field whose
  value is the id of the stream its command acts on, and the command declares that field with `idAttribute: true`.
  The generated reactor (JS and Go) sends to that stream, `event.data[<field>]`, and nothing else. The target used to
  be derived: the trigger's own stream, or a prefix plus the trigger event's id or its stream's. That could never
  reach an existing stream named by a field (a customer's, from a payment's `customerId`). **A document with an
  automation must add `targetIdField`**; import refuses one without it, or whose field a trigger event or the command
  lacks. An automation that creates something new for each trigger event now needs the trigger to carry that new
  thing's id.
- **Verify checks where an automation's command goes.** An automation scenario runs on the stream its trigger
  names, and fails if its command carries another value for the field, or if it shows no trigger event. Before, such
  a scenario passed with its command going to the wrong stream.
- `scaffold.Reactor` has `IDField` in place of `IDPrefix` and `PerEvent`.

### Added

- `reactors.TargetID(ev, field)`: the target id a generated Go reactor sends to. A reaction with no target id (the
  event lacks the field) is dropped with a warning, as one to an unknown aggregate is.
- `//@target <field>` on a JS reactor: the event field naming the target stream. Generated reactors declare it; the
  catalog shows it; an export needs it, and leaves out (saying so) a reactor without it.

### Fixed

- `go vet ./...` passes again: the authorize tests' policy keys name their fields.

## v0.22.0 — import refuses a document the schema refuses

### Changed

- **Import refuses a document the schema refuses.** A document is checked against the vendored eventmodelschema
  (4.2.0) before anything is generated, as dotnetcqrs's generator already does, and refused naming every problem
  and nothing else. Before, the importer refused keys it does not read but not keys the schema requires: a view
  scenario's caller given only a role (`subjectId` has been required since 3.8.0) imported cleanly. A split document
  is checked as the document it joins into, each problem named in its own file. **A document accepted before may
  now be refused**, and a Go program whose generated `register.go` parses its embedded document at start-up will
  refuse to start with it until the document is fixed. Validation uses `santhosh-tekuri/jsonschema/v6`, with
  ECMAScript patterns (`dlclark/regexp2`), and fetches nothing.
- The `pocketcqrs-domain` skill (`pocketcqrs skill install`) says what an import refused by the schema means.
- Of a `oneOf`'s alternatives, a refusal names the one whose constant matched (a hotspot target's `kind`), not the
  first one listed.
- Verify no longer says "the example data differs" when an automation scenario's only note is that its given event
  is the trigger, from another aggregate; that is said in brackets after "would append".

## v0.21.0 — schema 4.2.0, and Litestream no longer stalls

Reads eventmodelschema 4.2.0 (tag `v4.2.0`): `public` on an event or command. Fixes a secondary stalling
Litestream, found by the new kill tests.

### Added

- Schema 4.2.0: an event or command may carry `public` (`{"version": n}`), marking it part of its system's public
  contract, which eventmodelschema's new coordinating document checks across systems. The importer reads it (before,
  it refused the key, as it refuses every key it does not read) and generates nothing from it; an export declares
  4.2.0. A key beside it that the importer does not read is still refused.

### Fixed

- A secondary no longer stalls Litestream. `events.OpenReadOnly` kept idle connections open on the events file; on a
  copy followed by `litestream restore -f` (WAL mode with Litestream 0.5.17) an open connection holds a shared lock,
  so Litestream could never take the exclusive lock it needs to apply a transaction, and the secondary saw nothing new
  for good (on Linux). Read-only stores now keep no idle connections. The long-skipped
  `TestLitestreamFollowsUnderConcurrentReader` is the regression test, and passes.

### Tests

- Kill tests for the real replication transports, in `smoke/lite_replica_kill_test.go`: Litestream (`replicate` on
  the master, `restore -f` for the secondary, and the master, each killed twice part way through a burst of 600
  commands) and LiteFS (the secondary's `litefs mount`, the master, and the primary's `litefs mount`, each killed
  twice). Every acknowledged command has exactly one event on the master and the secondary ends holding exactly what
  the master holds. They found the stall above, and two restarts a supervisor must handle (in
  `docs/reference/cli.md`): a Litestream follow that cannot resume, and a LiteFS mount that needs a lazy unmount.
  `smoke/linux/Containerfile` is a Linux environment with both tools (Litestream 0.5.17, LiteFS 0.5.14).

- Kill tests for more of the platform (the fault-injection floor): the write path with batching
  switched off (`TestUnbatchedWritesSurviveRealProcessKills`), a JS projection killed part way
  through catching up (`TestProjectionCatchUpSurvivesRealProcessKills`: every row present and
  right, its position at the head of the log) and a reactor killed the same way
  (`TestReactorCatchUpSurvivesRealProcessKills`: every reaction exactly once, no dead letters).
  Each run checks its kill landed part way through, so a run cannot pass without testing anything.
- Kill tests for the outbox, both places it runs: an external caller (a real process, built
  from `smoke/extcaller/killcaller` under the smoke tag) killed part way through a backlog of
  third-party calls and follow-up commands (`TestOutboxSurvivesRealProcessKills`: every source
  has exactly one follow-up, no dead letters, the outbox empty), and the server killed part way
  through its effect functions' calls (`TestEffectOutboxSurvivesRealProcessKills`: every call made,
  no dead letters, the outbox empty). A repeated third-party call is reported, not refused:
  delivery is at-least-once.
- Kill tests for compiled-in Go consumers, which apply an event and then save their checkpoint in
  two steps: a Go projection (the tutorial's tasks projection) killed part way through 1,500
  creates and 500 completions (`TestGoProjectionCatchUpSurvivesRealProcessKills`: one row per
  task, title and completion right, its checkpoint at the head of the log) and a Go reactor
  killed part way through 600 reactions (`TestGoReactorCatchUpSurvivesRealProcessKills`: every
  task has exactly one follow-up). They run in `smoke/gokill`, a program built only under the
  smoke tag that adds its consumer when `GOKILL_CONSUMER` names it.
- Kill tests for replication, in the same-host shape (a secondary reading the master's
  `events.db`): a secondary killed part way through catching up on the master's log
  (`TestSecondaryCatchUpSurvivesRealProcessKills`: its Go and JS projections each end with one
  right row per task, at the head of the log, while the master's own projection was at the head
  throughout), and the master killed while commands are forwarded to it through a secondary
  (`TestForwardedCommandsSurviveMasterKills`: every command the secondary acknowledged has
  exactly one event on the master, and the secondary's read model catches up). The Litestream and
  LiteFS transports are not killed: they need their own binaries (and LiteFS needs Linux).
- The batching kill test now kills after the first acknowledged command. Its fixed delay from the
  start of the burst landed before any acknowledgment in 7 of 8 runs.

## v0.20.1 — the skill knows the workflow

The `pocketcqrs-domain` skill (`pocketcqrs skill install`) now describes a Go domain in its own
repository: `init go`, pocketcqrs as a Go tool and module version, `go generate`, the generated
`register.go`, upgrading with `go get -tool`, and that a checkout is only for an unreleased
version. No code changes.

## v0.20.0 — a Go domain in its own repository

A program with compiled-in Go domains now lives in its own repository and depends on pocketcqrs
as a module version, never its source: the supported workflow (docs/go-guide.md, "Your own
program"). Only the tutorial's domains are in pocketcqrs's own source.

### Added

- **`pocketcqrs init go <module> --model <document>`**: a new program's directory, with
  pocketcqrs required and as a Go tool (one version pins the generator and the library),
  `main.go`, `generate.go`, the document, a `Dockerfile` and the generated code.
- **The generated wiring.** `schema import --lang go` inside a Go module also writes
  `register.go` and the document it embeds: `New()`, `Register` (command permissions, the read
  models' collections, deciders protected where they carry personal data, projections,
  searches, reactors) and `Serve` (every read route). The hand-written wiring and read-model
  migrations a program needed before are gone. Outside a module it prints the lines, as before.
- **`Host.EnsureCollections`**: a compiled-in read model's collection, created and extended like
  a JS projection's `//@schema` (additive, typed), its record API superusers only.
  **`Host.AddReactor`**: a compiled-in reactor, registered only on the writer.
  **`functions.EnsureSchemas`**: the reconcile behind it.
- A smoke test builds a program with `init go` in a directory outside this repository, runs
  `go generate` through the tool dependency, and serves it.

### Changed

- `host.Options` and `host.Host` are the extension contract: what they export stays compatible
  within a minor version, and a change is named here.
- Tests, docs and comments name no application or private host: neutral fixtures in
  `authorize`, a neutral example key-service address, and v0.19.0's note on who asked for it
  removed.

## v0.19.0 — your own program with compiled-in Go domains

### Added

- **`host.Run(host.Options{...})`: the whole program as a function.** The bootstrap moved from
  `package main` into the importable `host` package; the stock `main.go` is now one call to it
  (plus `skill`, whose files are embedded from the repository root). An embedder's own `main.go`
  adds Go domains through three hooks: `Commands`, `Register(h)` (after the store, registry and
  engine exist, before the JS functions load) and `Serve(se, h)` (after the platform's routes).
  `examples/gohost` is the smallest such program; docs/go-guide.md, "Your own program".
- **`Host.DeclareCommands(doc)`**: a document's command permissions enforced at the gateway beside
  the JS deciders' `//@authorize`, kept across hot reloads; its `dataSubjects.erasure` admits
  `RequestErasure`. **`Host.AuthorizeSubjectCommand`** decides the other `dataSubject` commands.
- **`Host.AddProjection`** (engine, write guard and rebuild, as the platform's own),
  **`Host.WirePII`** (`pii.Wire` on the platform's registry, engine and checkpoints, with its own
  outbox), `Host.OwnRole`/`OwnSubjectID`, `Host.Context`, `Host.OnClose`.
- **`authorize.StockWith(StockConfig)`**: `Stock` plus a fixed policy table and erasure as a host
  decides. `Stock` is `StockWith` with neither and behaves exactly as in v0.18.0.
- **`emschema.Parse(name, raw)`**: `Load` for a document already in memory (an embedded one).

### Unchanged, on purpose

- The stock program: same flags, commands, boot order and behaviour. Its tests moved to `host/`
  with the code; the smoke suite runs the stock binary as before, and `examples/gohost` beside it.
- Erasure stays refused unless a host declares or wires who may erase.

## v0.18.0 — the stock server enforces who may send a command

### Added

- **`//@authorize <Command> <policy JSON>`**, a decider directive saying who may send a command.
  `schema import` writes it from the command's `requiredRole`, `fieldGatedRole`,
  `requiredOwnership.via` and `scope` (the same table verify checks scenarios against,
  `emschema.CommandPolicy`). A malformed line, an unknown key, a policy that declares nothing or a
  command not in `//@commands` is refused at load, never dropped.
- **The stock server enforces it at the gateway** (`authorize.Stock`), with nothing to wire: a
  refused caller gets `403` and nothing is recorded. The caller's role and subject id are the
  `--cqrsRoleField`/`--cqrsSubjectField` fields read rules already use; a superuser passes. The
  table (`cmdauth.Live`) is rebuilt at boot and on every reload that swaps deciders; the reload
  report's `commandPolicies` counts it.

### Unchanged, on purpose

- **Optional.** A command no `//@authorize` names is allowed exactly as before, so a document or a
  hand-written decider declaring no command permission behaves as it did. Before this, a stock
  server let every signed-in caller send every command even when the model said otherwise; only a
  Go host that wired `authorize.Authorizer` itself enforced it.
- **Erasure stays refused** on the stock server (the same message as with no hook,
  `gateway.ErasureRefused`): who may erase whom is a host's own `Authorize`.
- A Go embedder that sets its own `gateway.Config.Authorize` is unaffected.

### Fixed

- `docs/js-guide.md` said `//@rule` never changes an existing collection's rule; it has followed
  the declaration on every reconcile since that changed.

## v0.17.0 — who may request erasure, declared in the document

### Added

- **`dataSubjects.erasure` (schema 3.2.0, 3.7.1) is imported and enforced.** It says who may send
  `RequestErasure`: `self` for a caller's own subject id (or, with `via`, the subject ids a read
  model says the caller owns), `roles` for any subject's. `authorize.BuildErasureRequest(doc)` reads
  it into the new `Authorizer.ErasureRequest`; lint checks its `via` and warns when the document has
  no `pii` field. A split document keeps it from its manifest. The importer refused the key before.

### Changed

- **The `Authorizer` refuses every `dataSubject` command its document doesn't admit.** Before, a
  command with no policy was allowed, so wiring an `Authorizer` let any caller erase anyone, hold,
  approve or place a legal hold. Now the declaration admits `RequestErasure` only, and without it no
  one. A host that lets administrators erase directly, hold or approve decides so in its own
  `Config.Authorize` before calling the `Authorizer` (`docs/personal-data.md`). Other commands are
  unchanged.

## v0.16.0 — schema 4.1.0, a scenario names its actor's role

### Added

- **A command scenario can name its actor's role (schema 4.1.0 `when.role`).** Verify runs the
  command's authorization with it, as the gateway runs it with the caller's role: `requiredRole` and
  `fieldGatedRole` must admit it, and a `requiredOwnership` or `scope` whose `bypassRoles` name it is
  skipped. Before, a scenario held the command's required roles and none of its bypass roles, so a
  scenario about a bypassing role (a manager acting on any project's entries) was refused, and one
  about a refused role could not be written. A scenario without a role means what it did. The
  importer reads `when.role` (it refused the key before, failing closed), and an export declares
  4.1.0.

## v0.15.0 — schema 4.0.0, the erasure split, verify runs authorization

### Security

- **Nobody can give themselves a role through `users`.** Read models' access rules read the caller's
  role from their auth record (`@request.auth.role`, schema 2.7.0's `requiredRole` already did), but
  core's `users` collection allowed open registration and self-update of any field: with a `role`
  field added, any user could register as, or promote themselves to, any role. Every boot now ANDs
  `@request.body.<field>:isset = false` onto its CreateRule and UpdateRule for the role field
  (`--cqrsRoleField`, default `role`) and the subject field (`--cqrsSubjectField`), keeping the app's
  own rule. A superuser, or a command handled server-side, still sets them.

- **A command's authorization declarations combine.** `authorize.Authorizer` returned on the
  first declaration it met, so a role that satisfied `requiredRole` skipped `requiredOwnership` and
  `scope`, and a `fieldGatedRole` whose condition didn't apply allowed the command before `scope`
  was checked. Every declaration must now hold, as the schema says and dotnetcqrs does since
  `6649745`. A bypass role skips only its own declaration.

- **Erasure is closed by default.** With no `gateway.Config.Authorize` hook every command is
  allowed, so any signed-in user (or anyone, with `AllowAnonymous`) could send
  `dataSubject/{id}/EraseSubject` for any subject and destroy their key, irreversibly. The gateway
  now refuses every `dataSubject` command with `403`, recording nothing, until a hook is wired; then
  the hook decides, as for any command. Same rule as dotnetcqrs's gateway since 0.19.0. **Breaking**
  for a host that erases without a hook: wire one. See [docs/personal-data.md](docs/personal-data.md).

### Changed

- **Schema 4.0.0: a command scope names its member field.** The scope check compared the actor
  against a membership field every membership read model was assumed to have. Schema 4.0.0 requires
  `scope.memberOfVia.actorField`, the field of the membership read model compared with the actor;
  lint refuses a scope without it, and `authorize.Authorizer` compares through it. Its resolver hook
  is renamed `ResolveOwnSubjectID` (was `ResolveOwnStaffID`). **Breaking** for a document with a scope and no `actorField`, and for a
  host that set the old resolver. The vendored schema and its examples are upstream's 4.0.0
  (`6f0be44`), `emschema.SchemaVersion` is `4.0.0`, and an export declares it.
- **Verify runs a command's authorization before its decider.** Verify ran only the decider, so an
  `error` scenario about a refusal by an ownership `via` or a `scope` was reported as accepted. A
  command scenario now runs the command's authorization over read models projected from its `given`
  events, the same evaluation the gateway runs (new package `cmdauth`, which `authorize` now
  delegates to; `emschema.CommandPolicies` builds the table, `authorize.BuildPolicies` is that). A
  scenario names an actor, not a role, so it holds the command's required roles and no bypass role.
  Schema 4.0.0 (upstream `aa14961`) adds `scope.message`: the scope refuses with it, verify compares
  it with the scenario's message, and the gateway's `403` carries it (an `Authorize` hook returning
  a `*cmdauth.Refusal` is answered with its message).
- **Generated existence refusals name the aggregate in words.** "loanRequest does not exist" is now "loan
  request does not exist", as a document's own error scenarios write it (likewise "already exists", "has
  ended", and a state owner's default refusal; an acronym run stays as written). A one-word aggregate reads as before. A host matching the old text
  of a multi-word aggregate's refusal must follow it.
- **A JS projection reads only its own collections; a reactor reads nothing.** **Breaking**
  for code that did otherwise. A projection's `pb.findRecord`/`pb.query` of a collection it doesn't
  declare with `//@schema` now throws, so the projection blocks at that event: another read model is
  a fold at whatever point it had reached, so a rebuild could come out different. Subscribe to the
  events it is built from instead (`examples/pb_functions/orders_by_customer.js` now keeps its own
  rows rather than reading `orders`). A dry run, fixture or whole-log, serves the projection's own
  simulated rows to those reads, so a read-modify-write projection verifies, and `dryrun projection
  --diff` is clean for one; a filter the simulation can't evaluate (anything beyond `field = value`
  and `field != value` terms joined by `&&`) is refused rather than answered with nothing. A
  reactor has no `pb`: which command to send is a write-side decision and a read model lags, so the
  facts come from the event and the target decider refuses what doesn't hold. The importer's note on
  an automation that consults a read model says that now, instead of pointing at `pb`.

- **`schema import` fails closed.** It used to drop every key it didn't read, so a document using a
  newer schema feature (a read model's `selfAccess`, a command's `refuseWhen`, a removal) imported
  into code that quietly lacked it. Now every key is checked against what the importer reads, and
  the document is refused, naming each feature and where it is, before anything is generated. The
  check is an allow-list, so a feature added upstream later is refused too. See
  [docs/schema.md](docs/schema.md), "What it can't apply is refused". **Breaking for documents**
  that use any schema feature from 3.2.0 on: they were imported without it before, and are refused
  now.
- **An `error` scenario passes only on its own refusal.** Any refusal used to pass, so a
  refusal the model declares and the code lacks was reported as working. The decider's message must
  equal `then.error.message`. A command scenario's `when.actor` and `when.at` (schema 3.10.0) are now
  read and passed to the decider as `command.actor` and `command.now`, instead of fixed values.
- **A JS decider's refusal is the text it threw.** It used to be goja's rendering, with the stack
  appended (`Error: order already exists at decide (order.js:21:33(22))`). That is what the gateway
  returned to callers, and what an error scenario has to match. Now it is `order already exists`. A
  runtime error keeps its class name (`TypeError: ...`): that is the decider failing, not a rule
  refusing.
- **A stream that ended is ended for good.** An `endsStream` event reset `exists`, so the
  create's own "already exists" check passed again and a create restarted the stream: a deleted
  record could be created again under its old id. Now the end also sets `ended`, and a `once`
  command refuses an ended stream (`<aggregate> has ended and cannot begin again`), in both the JS
  and Go generators. An end is not final only where a scenario shows a create beginning the
  stream again after it (an assign after an unassign); the importer then sets the command's new
  `canBeginAgain`. An aggregate with no final end generates exactly as before. Same rule as
  dotnetcqrs. Regenerate a decider to pick it up; existing generated files are not rewritten.
- **Consumer registration order is documented as when, not a guarantee.** Each consumer reads
  to the head as it is when its turn comes, so one registered later can be ahead of an earlier one.
  `main.go` said JS projections "may read Go-maintained collections" (which rule 4 forbids) and the
  search index's rotation claimed to need the order; it doesn't, since it switches over only once
  the rebuild has caught up. An engine test now pins the claim, as in dotnetcqrs.
- **Generated reactors send their command to the right stream.** An automation acting on its
  trigger's own aggregate sent the command to `<prefix>-<id>`, a stream that never exists, so it was
  refused: the worked example's auto-ship never shipped an order. It now targets the trigger's own
  stream. A create on another aggregate was keyed by the source stream, so the second trigger event
  on one stream hit "already exists" and its target was never created. It is now keyed by the
  triggering event (`<prefix>-<event id>`), as dotnetcqrs's are; a redelivery still targets the same
  id. The scaffold `Reactor` gains `perEvent`. Regenerate reactors to pick it up.
- **`events import` marks imported events instead of moving checkpoints.** It used to
  fast-forward every effect consumer's checkpoint past the batch. A checkpoint is one number, so
  that also skipped whatever a lagging reactor had not reached yet, and it was saved after the
  import committed, so a running server could act on the imported events in between. Now the store
  marks each imported event (`"imported": true` in its metadata, refused on a native append), and
  the engine does not run an effect-tier consumer (`consumers.Effect`: reactors, event-triggered
  functions, the external caller) for a marked event. One that folds its own state
  (`consumers.Folder`; Go reactors) is handed it to fold. Projections apply it as usual.
  `packs.ImportEvents` loses its checkpoint and consumer-name parameters and
  `ImportEventsResult.AdvancedCheckpoints`. **Breaking** for a Go embedder calling it, or with an
  effect consumer of its own: implement `consumers.Effect`.
- **`projection rebuild` is a request the server's engine carries out.** It used to wipe the
  collections, reset the checkpoint and replay with an engine of its own, beside the server's: rows
  deleted under the server's engine, events applied twice, two checkpoints overwriting each other
  (and on a secondary it failed outright). Now the CLI, and the new
  `POST /api/cqrs/admin/projections/{name}/rebuild`, only record the request in the node's own
  `data.db` (`projections.RebuildRequests`). The engine wipes, resets and replays between its
  passes (`consumers.Engine.Rebuilds`/`Wipe`), so it stays the only thing that runs a projection,
  and no lock or "server running" flag is needed. A repeated request is one request. While it
  replays, the read model is partial, and command authorization that reads it (`via` ownership,
  `scope`) refuses until it catches up: see [docs/reference/cli.md](docs/reference/cli.md#projection).
  The dashboard's Consumers page has a **Rebuild** button on each projection's row, which makes the
  same request.
- **A `//@schema` collection's read rule follows its declaration on every boot and reload.** It was
  set only when the collection was created (the additive-only reconcile), so an access rule added
  to the model never reached an existing collection, which stayed as open as it was first made. Now
  reconcile sets `ListRule`/`ViewRule` to the `//@rule` (or `--cqrsSchemaDefaultRule`) every time,
  and logs a change. A rule set by hand in PocketBase's admin UI is put back to the declared one.
- **Read access is generated from the model** (JS target): `selfAccess` (3.2.0, without `via`) and
  `grantsAccess` scopes (3.8.0) join `requiredRole` in each read model's generated `//@rule`, so
  PocketBase enforces the whole access rule on lists, views and realtime. A read model declaring
  none is `authenticated` (3.8.0: every signed-in caller), no longer the deployment default.
  `schema import --roleField`/`--subjectField` name the auth-record fields the rules read. Tested
  by running the generated rules through PocketBase's own record API as each kind of caller.
- **Outcomes, with hand-written hooks (schema 3.3.0/3.12.0/3.13.0).** A slice's outcomes become the
  command's ordered alternatives in both generated deciders: declared `when` conditions, `set`
  values, and, for `when: "hand"` and `repeated` events, hooks. On the JS target the decider names
  its hooks with the new `//@hand <file>` and `//@hooks` directives; the loader compiles the hand file
  into the decider's own program and VM, and refuses a decider whose hand file is missing or lacks
  a hook. On the Go target the decider calls functions in `<aggregate>_hand.go`. The import writes
  `.example` skeletons. Verify reports a scenario a hook decides as HAND when its events fit a
  declared alternative. Events tagged with an aggregate that no slice produces are now folded by
  its decider (`Domain.Folds`). Upstream's `conditional-outcomes.json` and `repeated-outcomes.json`
  import and verify (HAND where a hook decides).
- **A `sumOfItems` column is json**, so its null before every item carries the subfield
  stays null; a PocketBase number field read it back as 0, which the Go check reported against
  upstream's `rows-per-list-item.json`. A Go host's migration declares the column json too.
- **Erasure requests, and an opt-in module that governs them, ported from dotnetcqrs
  with the same names.** The core `dataSubject` aggregate gains `RequestErasure` (`ErasureRequested`:
  who asked, why, when), beside `EraseSubject`; a request erases nothing, and with only `pii` nothing
  acts on one. New package `retention` governs requests: `HoldErasure` (↔ review), `ApproveErasure`,
  `PlaceLegalHold`/`ReleaseLegalHold` (blocking approval and erasure), a business-owned `Policy`
  (`PeriodPolicy`, `CompositePolicy`, `AllowAll`, `SubjectActivity`), and the `Governor` (asks the
  policy, approves or holds, erases once approved; held requests are reviewed by an outbox entry due
  on the review date, not a timer loop). `retention.Wire` registers its decider in place of the
  core's (`pii.Wire` now keeps a `dataSubject` decider already registered, so the order doesn't
  matter). Reasons are short codes (200 characters at most). Roles are the host's to declare in its
  `Authorize` hook; an administrator's queue is an ordinary read model (`examples/erasurequeue`).
- **A secondary wakes when LiteFS applies the master's transactions.** `--cqrsLiteFSEvents`
  follows LiteFS's `/events` stream (package `litefswatch`) and nudges the engine (new
  `Engine.Nudge`) on each transaction applied to the log, after it is readable; the 1 s tick stays as
  the guarantee. A dropped stream is subscribed to again, 1 s doubling to 30 s.
- **Effect functions run off the engine's pass.** On the master the server records each effect
  function's work in `outbox.db` and its outbox worker runs it (the current code after a reload:
  `adminapi.State.RunQueuedEffect`); one attempt and a dead letter on a throw, as before.
  `GojaRuntime.SetOutbox`/`RunQueued`; a runtime with no outbox runs effects inline.
- **The KMS key destroyer can work from an outbox.** `pii.WireOptions.Outbox`: the destroyer
  records each erasure and `Wire` runs a worker that destroys the key, retrying a failing facade by
  due time (1 s doubling to an hour), never giving up. `pii.RegisterCacheEvictor` takes the outbox
  (breaking: a new parameter) and seeds the evictor before the earliest erasure still waiting, so the
  evictor's guarantee (every erasure before it has its key destroyed) holds. Two workers on one
  outbox file are each woken by an enqueue.
- **An outbox for work that calls out of the process.** New package `outbox`: work recorded in
  its own SQLite file, keyed by what asked for it (a redelivery records it once), and a `Worker` that
  takes each entry when due and hands it to its consumer's `Handler`, which says done or when to try
  again. The worker waits for the next due entry or a nudge from an enqueue, never a fixed pause.
- **extcaller works from the outbox (breaking: `Config.Outbox` is required).** `Apply` only records the
  work; `Consumer.Worker()` does it: the call, then the follow-ups (kept in the entry, so a retry
  never calls out twice). A failed call, or a follow-up answered with a conflict (re-decided by the
  gateway on the next try), 503 or 504, is due again after `RetryPolicy.Backoff`; it used to sleep
  between attempts inside the engine's pass and dead-letter every conflict. `extcaller.RetryableError`
  marks a retryable dispatch for a `Gateway` of your own. `cmd/extcaller` gains `-outbox`.
- **One transaction per projected event.** A projection's row ops for an event and its position
  now commit together in one PocketBase transaction in `data.db` (table `_cqrsPositions`), so a crash
  or a failing op can't leave an event half applied, or applied without its position (and applied
  again). New `consumers.Committer` (the engine calls `Commit` in place of `Apply` then
  `SaveCheckpoint`) and `consumers.ErrNoCheckpoint` (a store with no position yet: the engine reads
  the old one, so an upgrade carries on rather than replaying). `projections.Commit` and
  `projections.Positions` are the pieces; JS projections and generated Go projections use them. The
  dry run reports the position it reached (`ProjectionDryRun.Position`), as `Commit` records it.
- **`schema verify --lang go` runs the scenarios against the Go code itself.** The generated Go (hand
  hooks as stand-ins reporting HAND), or with `--functions` a host's own Go packages, compiled with
  the new `verifyharness` package in a scratch module and run once: deciders through the registry
  (nothing appended; personal data sealed and revealed by an in-memory key service), projections
  against a PocketBase test app per view scenario. The answers are compared by the same code as the
  JS check. `--pocketcqrs` names the checkout to build against. On a large model (fourteen aggregates): 300
  pass, 1 known failure, 27 HAND, the same as the JS check and dotnetcqrs.
- **Generated Go date fields are `events.Date` (breaking for hand-written code that used `time.Time`).**
  It reads a calendar date, an RFC 3339 date-time or PocketBase's layout, and writes a calendar date
  back as one. `time.Time` read RFC 3339 only, so the generated Go couldn't fold a model's own
  `2026-09-15` (found by the Go check: 148 of a large model's scenarios failed on it).
- **Verify reads a row's date as PocketBase serves it:** `2026-09-15 00:00:00.000Z` matches the
  model's `2026-09-15` (midnight, as dotnetcqrs's harness matches) or the same instant in RFC 3339.
  View rows only.
- **`pii.RevealAll`** opens every personal-data envelope in a decoded JSON value.
- **Fixed (layout change): `schema import --lang go` writes each aggregate to `<out>/<package>/`.** It
  wrote every aggregate's package into one directory, which doesn't compile once there are two
  (a large model had fourteen). A single-aggregate import moves down one directory too.
- **`schema verify`, standalone, and against a host's functions.** Runs a document's scenarios
  with nothing written and exits non-zero when one fails (HAND is not a failure); like `import`, it
  never boots PocketBase. `--functions <dir>` runs them against a host's own deciders, hand files
  and projections by name, as dotnetcqrs's host check does: a hook really decides its scenario, and
  a hand projection's view scenarios run. A file the host lacks is a skip that says so.
  `emschema.VerifyWith` and `VerifyOptions.Host` are the API.
- **Verify reads a row's unset bool column as false,** as PocketBase serves it and as dotnetcqrs's
  harness compares it. Event payloads stay strict, and so do other types (unset text is not "").
  With this a large model verifies as it does on dotnetcqrs: 300 pass, 1 known failure (a
  hand-queried preview), 27 HAND.
- **Fixed: verify binds a self-access param a scenario sends without a caller.** Such a scenario
  reads as a role holder, and the value it sends names the subject, as dotnetcqrs's harness does;
  it admitted nothing. A named caller's own id still wins over the value sent.
- **Fixed: a toggle's events merge their own fields too.** An event a toggle derives from was a
  derivation trigger only, so flagging a record set `cleared` but never the reason it carried. Its
  fields now land on its row as well, in both projections, as dotnetcqrs seeds them. Count, sum and
  groupBy drivers, which are another stream's, still don't merge.
- **Fixed: an automation whose scenarios show its target stream both fresh and already there is an
  upsert,** as dotnetcqrs maps it, not the stream's create. Two automations recording on one ledger
  were both its create, and the import stopped ("a stream has one beginning"); a large model
  hit it.
- **Hand-written projections (schema 3.17.0 `projection: "hand"`).** The import writes no projection
  for such a read model, only `<collection>.js.example` / `<collection>.go.example` to start from;
  its query route is still generated. Verify reports its view scenarios as HAND. Upstream's
  `hand-projection.json` imports and verifies.
- **Fixed: the Go import now writes `<aggregate>_hand.go.example`.** The outcomes release said it did;
  the skeleton was built but never emitted.
- **A row per group of a list (schema 3.16.0 `rowsPerListItem`, `sumOfItems`).** A read model can
  keep a row per group of a stream's list items (a delivery's load per depot), keyed
  `<stream>|<group>`, with a subtotal summed over the row's items once every item carries it. A new
  host op, `itemRows`, plans the rows from the stream's state, which the host keeps in a
  superusers-only companion collection `<collection>_streams`; the dry run plans them the same way,
  so scenarios verify. The Go target uses the same planner, `projections/itemrows`. Upstream's
  `rows-per-list-item.json` imports and verifies.
- **`//@rule <collection> superuser`.** PocketBase's nil rule: superusers only.
- **Fields set by event (schema 3.16.0 `byEvent`).** A read-model field set to a literal per event,
  applied after the event's own row update in both generated projections (JS and Go), so it sits
  beside a plain merge or a count/sum. Events it doesn't name leave it as it was; a literal of the
  wrong type for its field is refused.
- **Rows keyed by a field of the event (schema 3.14.0).** A read model's `rowKeyField` keys every
  row it writes, merges, toggles and removes by that event field instead of the stream, in both
  generated projections; the import refuses it when an event lacks the field.
- **Ownership from the aggregate's own state (schema 3.15.0).** `requiredOwnership.stateField` is
  generated into both deciders: after the existence checks, the owner field is compared with the
  command's actor, and anyone else is refused as forbidden. New `decider.Forbidden`/`IsForbidden`;
  a JS decider throws an `Error` named `Forbidden`; the gateway answers `403`. Lint accepts
  `stateField` without `via` (it wrongly rejected it) and refuses both, or `bypassRoles` with
  `stateField`. `authorize` builds no read-model policy for it. **Breaking (Go API):**
  `emschema.CommandOwnership.Via` is a pointer. Upstream's `state-ownership.json` imports and
  passes.
- **Refusals are generated (schema 3.10.0/3.11.0).** A command's `refuseWhen` rules become ordered
  checks in both generated deciders after the existence checks, with one shared semantics (unset is
  its own value; a numeric comparison with an unset value never holds). Fields are checked at
  import. Upstream's `refusals.json` imports in full and all its scenarios pass; both targets run
  the same 13 cases in tests (the Go one compiled and run in its own module).
- **Removals are generated (schema 3.9.0).** A read model's `removedByEventIds` delete the row their
  stream targets, first thing in both generated projections; the import refuses one that isn't in
  `builtFromEventIds`. Upstream's `read-access.json` now imports in full, and all its scenarios pass.
- **Scenarios can name their `caller` (3.8.0), and verify runs the generated rule for them.** A
  `stateView` scenario's rows go into a scratch PocketBase app with the exact `//@rule` the import
  generated (and the collections a granting scope joins), and only what PocketBase's own rule engine
  lets that caller see is compared. `caller` leaves the importer's refused set.
- **Live read routes.** Every generated read route gets `GET /api/cqrs/rm/{collection}/live`
  (server-sent events): the route's own result for the viewer, under the same access rules and
  reveals, then a new one each time a committed write (PocketBase's after-commit record hooks) or an
  erasure (`pii.Cache.OnErased`, new) changes it, coalesced, unchanged results not pushed; `event:
  expired` when the token expires. This is option A for personal-data read models, whose locked
  record API gets no PocketBase realtime. See [docs/personal-data.md](docs/personal-data.md).
- **The Go target's read route applies the same rule.** `queryroute.Spec` gains `SelfParam` and
  `Grants`, and `SelfSubject` now comes from the read model's `selfAccess`, not from its personal
  data. **Breaking:** a personal-data read model that declares no `selfAccess` no longer lets a
  subject read their own rows through `SubjectOf`; declare `selfAccess` in the model. Registering a
  route with self or granted access and no `SubjectOf` hook fails. Any read model with an access
  rule has its record API locked to superusers, not only personal-data ones.
- The vendored schema is **3.17.0** (`testdata/eventmodelschema/`; 3.1.1's copy, which the
  round-trip tests use, moved to `testdata/eventmodelschema/v3.1.1/`), and an export declares
  3.17.0.

## v0.14.0 — personal data, crypto-shredded

The port of dotnetcqrs's personal-data support:
- `pii` fields are encrypted per data subject through the key-management facade, before they reach
  the log;
- erasure destroys the key;
- generated read routes reveal PII per page;
- `match` filters become search indexes, blind for personal data.

It shares dotnetcqrs's wire format, status codes and pinned normalizers, so stored values and
hashed indexes agree across stacks. **Breaking for documents:** schema 3.1.1, where a `pii` field
needs `piiSubject`. **The JS target refuses `pii`** until it gets its own support, so the worked
example imports with `--lang go`. Not yet run against a live facade: only the in-memory client and
an HTTP stand-in. Released on `go test ./...`, `go vet` and the smoke
suite on Windows (BLUEFAN), where the LiteFS/Litestream replication checks skip (Linux-only);
nothing in this release touches replication.

### Added

- **Personal data, crypto-shredded** (the port of dotnetcqrs's PII support; see
  [docs/personal-data.md](docs/personal-data.md)). With `schema import --lang go`, a `pii` field is
  encrypted under its data subject's key (the key-management facade) before it reaches the log.
  Erasing the subject (`dataSubject/{id}/EraseSubject`) destroys the key, so every copy becomes
  unreadable. The protections:
  - `$pii` envelopes from callers are refused with `400`; an erased subject is `410`.
  - The batching queue only ever holds sealed values.
  - Without its protector, a command fails rather than store plaintext.
  - `Decide` sees plaintext through a reveal on demand, and stays pure.
  - New packages: `kms`, `pii`, `queryroute`, `searchindex` and `match`.
- **Generated read routes**: `GET /api/cqrs/rm/{collection}` per read model.
  - Access: `requiredRole`, plus optional self-access (a person reads their own rows).
  - PII is decrypted per page; erased values read `{"$redacted":true}`.
  - Collections holding personal data are locked to superusers in PocketBase's own record API.
- **Search** (`match` filters, schema 3.1.0/3.1.1), indexed in `search.db`:
  - blind HMAC indexes for personal data;
  - normalizers pinned byte for byte with dotnetcqrs;
  - erasure purge, and key rotation without downtime.

### Changed

- **Schema 3.1.1** (from 2.7.0). 3.0.0 is breaking for documents: a `pii` field now needs
  `piiSubject`.
- **The JS target refuses a domain with `pii` fields** instead of writing them as ordinary columns.
  The worked example now has one, so `schema import` of it needs `--lang go` for now.
- `events.NewEvent` gains `Payload` (typed, encoded by the registry after its protector runs). The
  store refuses one that wasn't encoded.
- `consumers.OwnCheckpoints` lets a consumer keep its position somewhere other than the engine's
  store.

## v0.13.0 — the health/telemetry contract 1.0

The cross-stack health/telemetry contract 1.0, identical to dotnetcqrs v0.17.0: an ops port with
`/healthz`, `/readyz` and `/metrics`, drain on shutdown, the writer heartbeat and replication
freshness, and the optional telemetry push. This is the first release with the ops port, so the
contract is frozen from here (its section 11). Released on a hand-run conformance probe on Linux
(m5): every launched and passive check passes, and the replication states are driven through real
LiteFS and Litestream by the smoke suite (`TestReplicationStatesViaLiteFS`,
`TestReplicationStatesViaLitestream`).


### Added

- **Ops port and `GET /healthz`** (cross-stack health/telemetry contract 1.0, sections 2-3;
  identical to dotnetcqrs). `serve` binds `--cqrsOpsPort` / `CQRS_OPS_PORT` (default `10056`,
  provisional; `--cqrsOpsBind` / `CQRS_OPS_BIND` sets the address, default every interface) before
  anything else and answers `/healthz` there: `status`, `contract_version`
  and the node-identity fields, `null` while booting. An invalid or taken port stops the node from
  starting. New package `opsport`; `nodeidentity.Hostname` exposes the `unknown` fallback. See
  `docs/reference/cli.md`, "Ops port". `/metrics` follows.
- **`GET /readyz`** (health/telemetry contract section 4, lifecycle and read models; identical
  to dotnetcqrs): `503` `starting` while booting, `503` `catching_up` until every projection is
  within `--cqrsLagThreshold` (default `5s`), then `200` `ready`. Projections behind or blocked
  report `projection_behind` / `projection_blocked`, `degraded` on a master and `not_ready` on a
  secondary; a master past `--cqrsCatchUpDeadline` (default `60s`) serves anyway.
  `consumers.Engine.Status` reports each consumer as current / behind / blocked with its lag in
  positions and seconds; `consumers.ReadModel` / `IsReadModel` say which consumers count (any
  that own collections, i.e. every projection).
- **Telemetry push** (health/telemetry contract section 8; identical to dotnetcqrs). `--cqrsTelemetryURL` /
  `CQRS_TELEMETRY_URL` (the scheme selects the transport; unset is off) and `--cqrsTelemetryInterval` /
  `CQRS_TELEMETRY_INTERVAL` (seconds, default 15) switch on a best-effort push of the section-6 series as JSON
  to the subject `cqrs.telemetry.metrics.<node_id>`: on connect, on the interval, and once as draining begins.
  Package `telemetry` holds the transport interface, settings, payload and publisher; the NATS client is
  `telemetry/natstransport` (new dependency `nats.go` v1.50.0, kept at the version that leaves the module on Go 1.25).
  `/metrics` and the push render one `opsport.Snapshot`. A failing bus never touches `/healthz` or `/readyz`.
- **Drain on shutdown** (health/telemetry contract 4.7; identical to dotnetcqrs). On `SIGTERM`/Ctrl+C
  `/readyz` goes `not_ready` / `draining` first (`opsport.Health.BeginDraining`), the HTTP server
  finishes in-flight requests (PocketBase's own handler would cut them off after 1s), then the
  consumers finish the event in hand and stop. `--cqrsDrainDeadline` (default `5s`, replacing a fixed
  constant) bounds all of it. See `docs/reference/cli.md`, "Draining".
- **`GET /metrics`** (contract sections 6-7; identical to dotnetcqrs): every `cqrs_` series in
  the Prometheus text format from the first scrape, outcome counters zero-initialised, the fixed
  duration buckets. `gateway.Config.Metrics` (a `CommandRecorder`, nil records nothing) counts
  each command by the status it answered, 401s included; `opsport.Metrics` renders the series.
- **Writer heartbeat and replication freshness** (contract section 5; identical to dotnetcqrs):
  a master upserts a `writer_heartbeat` row in `events.db` (schema v5; never an event) every
  `--cqrsHeartbeatInterval` (1s) with its node id and `--cqrsOpsURL` / `CQRS_OPS_URL`. A secondary
  reports the row's age as `write_lag_seconds` and, past `--cqrsStaleThreshold` (5s), asks the
  master's `/healthz`: `replication_stale` as `not_ready` (master up) or `degraded` (master
  down); no row is `replication_unknown`. `events.Store.WriteHeartbeat` / `ReadHeartbeat`;
  `opsport.ReplicationMonitor`, `RunWriterHeartbeat`, `AdvertisedURL`.
- **Required dependencies, mode and functions in `/readyz`** (contract section 4.6; identical to
  dotnetcqrs): `event_store` and, on a secondary, `writer`, checked every
  `--cqrsDependencyCheckInterval` (5s), down after `--cqrsDependencyFailures` (3) failures in a
  row; `event_store_unavailable` / `dependency_unavailable`; maintenance mode is `degraded`,
  `maintenance`; skipped JS functions are `degraded`, `functions_skipped`. `opsport.Dependencies`.

## v0.12.0 — node identity, cached auth-verify for the read-only ops routes

Node identity per the cross-stack node-identity contract 1.0 (identical to dotnetcqrs v0.16.0),
and the read-only ops routes' auth-verify decided and built (Shape C').

### Changed — behaviour existing deployments will notice

- **The five read-only, capability-gated ops routes verify through a cache.** `/api/cqrs/events`,
  `/streams`, `/deadletters`, `GET /admin/mode` and `/catalog` now use
  `authverify.RequireCapabilityCached` instead of a fresh verify with the master on every request:
  cached for `--cqrsOpsVerifyCacheTTL` (new, default 30s, separate from `--cqrsVerifyCacheTTL`),
  with the same opt-in grace through a master outage. A revoked token therefore keeps working on
  these routes for up to that TTL. Every mutating or superuser-only route (dead-letter
  retry/dismiss, `POST /admin/mode`, function admin, dryrun, scaffold, reload) is unchanged:
  `RequireSuperuser`, fresh. Serving a stale cached verdict is logged as a warning
  (`Verifier.WithStaleLogger`), never silent. See `docs/reference/cli.md`, "How auth works across
  nodes".

### Added

- **Node identity** (cross-stack node-identity contract 1.0). `serve` resolves a `node_id` before
  listening and logs it with `identity`, `instance`, `host`, `role` and `started_at`: an assigned
  `CQRS_NODE_ID` (or the new `--cqrsNodeId`) wins; otherwise `pb_data/node-id`, generated as a
  UUIDv7 on first boot. An unwritable data dir or a damaged `node-id` gives an `ephemeral` id and a
  logged warning or error; the file is never overwritten. An invalid `CQRS_NODE_ID` (outside
  `^[A-Za-z0-9_-]{1,64}$`) refuses to start. New package `nodeidentity`. Nothing reports the id
  over HTTP yet; the health/telemetry endpoints will. See `docs/reference/cli.md`, "Node identity". `instance` is
  `CQRS_INSTANCE` (or `--cqrsInstance`) if set, else the application name; an unreadable hostname
  is reported as `unknown`.

### Tests

- **Smoke tests build each binary once per run** and copy it per test, instead of `go build` per
  test. The full smoke suite dropped from ~11 min to under 4 on a 2-core machine.

## v0.11.0 — runtime-contract fixes, events.db slice/merge, schema 2.3.0–2.7.0

Five fixes found while specifying the cross-stack health/telemetry contract (every node state and
what it reports), a month of codegen catch-up with dotnetcqrs, and an importable admin API.

### Changed — behaviour existing deployments will notice

- **Gateway status codes: only a decider's own verdict is a 400.** `Registry.DecideWithMeta` marks
  whatever `Decide` returns (Go) or throws (JS) as `decider.RejectionError` (message unchanged,
  original reachable via `Unwrap`); `Decide` itself is untouched. Everything else is no longer
  reported as a rejection: a busy or locked event store is **503** with `Retry-After`, any other
  failure (upcaster fault, JS timeout, missing `decide()`, malformed result — adapters mark these
  with `decider.Fault`) is **500**. Previously all of these were 400. See
  `docs/reference/gateway.md`. dotnetcqrs `v0.15.0` classifies rejections the same way.
- **Reactors, effect functions and cron run on the master only.** They were registered on every
  role, so a secondary re-ran every effect and cron job (an effect called twice per event with one
  secondary) and its reactors and dead-letter writes failed against the read-only replica. Applies
  at boot and on hot reload; the reload report gains a `sideEffects` field. Projections still run
  everywhere.
- **Clean shutdown.** An `OnTerminate` hook stops the consumer engine, batch writer and pruners on
  a shared context, waits up to 5s for the in-flight event delivery or batch commit to finish, then
  closes this binary's stores. Previously they ran on `context.Background()` and were never told to
  stop.

### Added

- **`--cqrsRequireExistingEventLog`** (master, opt-in): refuse to start when `events.db` does not
  already exist, instead of silently creating an empty log — the failure mode when a master starts
  before its LiteFS mount. Default behaviour unchanged. See `docs/reference/cli.md`.
- **`adminapi` package**: the catalog/ops/admin HTTP routes are now importable, via
  `adminapi.RegisterRoutes`, for embedders reconstructing their own `main.go`.
- **`events export` / `events import [--dry-run]`**: slice an aggregate set's events out of one
  `events.db` into a pack and merge it into another, with collision refusal before any write.
  `pack export` gains `--aggregates`.
- **Codegen, schema 2.3.0 → 2.7.0** (ported from dotnetcqrs): `groupBy` derivations,
  `readModel.filters` (`dateRange`), command authorization (`requiredRole`, `fieldGatedRole`,
  `requiredOwnership`, `scope`), `readModelQuery.asOf`, `readModel.requiredRole`; ordered-fold
  create/update evidence, `endsStream`, scoped read models, JS-target fold support, and per-row
  named-list `stateView` results in verify.
- **`docs/concepts.md`**: CQRS explained for readers coming from CRUD.

### Fixed

- **Catalog on a secondary reports its own checkpoints** (`GET /api/cqrs/catalog`), not the
  master's replicated ones.
- **Dead-letter writes on a read-only store** return `events.ErrReadOnly` instead of an opaque
  SQLite error.
- **emschema: a fan-out automation is not a create** — an automation dispatching to existing
  streams no longer collides with the target aggregate's real create.

### Known issues

- `TestSecondaryVerifyCacheRidesOutMasterOutageThenFailsClosed` and
  `TestSecondaryVerifyGraceServesThroughOutage` (smoke) fail, as they already did before this
  release: the catalog route re-verifies with the master on every request, so it cannot ride out a
  master outage on a cached verdict. Tests or route to be reconciled.
- The termination hook's real signal path is covered by unit tests only; its smoke test skips on
  Windows.

## v0.10.0 — extcaller moves in from pocketcqrs-extensions

### Added

- **`extcaller` (package + `cmd/extcaller`)**, moved here from `pocketcqrs-extensions` (its own
  `v0.1.1` there), history preserved via `git subtree`. A deliberate, named exception to "core stays
  small and reviewable": general-purpose enough to be expected by any consumer of this project,
  unlike the more opinionated/proprietary components that stay in `pocketcqrs-extensions`. Still
  never reachable from `Decide`/`Evolve` — a plain `consumers.Consumer`, same tier as a reactor, out
  of process. See the README's "extcaller — the external-service-caller" section.
- **`internal/gatewayclient`, `internal/localstore`** — moved with `extcaller`, kept `internal/`
  (this repo's first use of that convention) since nothing outside `extcaller`/`cmd/extcaller`
  currently needs them; revisit if a future component does.
- **`smoke/extcaller/`** — the `extcaller` smoke suite, moved and kept in its own subpackage: both
  it and this repo's own `smoke/harness_test.go` independently define a `harness` type with the
  same helper method names, so they can't share one package. CI now runs `go test -tags=smoke
  ./smoke/...` to cover both.

### Changed

- **`pocketcqrs-extensions` dropped its dependency on this module entirely** (`v0.2.0`) — nothing
  left there (`service_accounts`/`cmd/serviceaccount`) ever imported it directly.

## v0.9.0 — end-user auth, capability-scoped ops access, and Go-native schema codegen

Core ships its own end-user auth primitive and a Microsoft/Entra sign-in path for it, ops routes
gain a real capability tier below superuser instead of all-or-nothing, and `schema import` can
now generate Go instead of just JS.

### Added

- **`users` collection** (part 1): a shipped, app-extensible end-user auth primitive,
  deliberately separate from `roles`/`_superusers` (ops/dashboard access) and
  pocketcqrs-extensions' `service_accounts` (non-human integration credentials). Carries no
  `capabilities` field, so a self-registered user can never satisfy `RequireCapability` or
  `RequireSuperuser` no matter what an app adds to the collection. Registered unconditionally in
  `main.go`, same posture as `roles`; `ensureCollection` is create-only so an app's own migration
  can extend the shape afterward without a later boot reasserting it.
- **Microsoft/Entra sign-in for `users`** (completing it): a login/callback route pair
  plus a session-cookie bridge. The callback exchanges the code via a loopback call to PocketBase's
  own `auth-with-oauth2` endpoint at a new `--cqrsSelfAddr`, rather than reimplementing the
  exchange — that endpoint is already on `authforward`'s forwarding suffix list, so a
  `--cqrsRole=secondary` running `--cqrsForwardAuth` gets the split-brain protection for free.
  `--cqrsSelfAddr` is operator-set, not header-derived, since a header-derived outbound call target
  would be an SSRF primitive; the public `redirect_uri` sent to Microsoft stays header-derived
  because Microsoft's own allowlist is the real control there.
- **Capability-based access below superuser for read-only ops routes** (first slice):
  a `roles` auth collection with a `capabilities` JSON field, and
  `authverify.RequireCapability` — collection-agnostic, so a future role/permission field on a
  different collection composes with no gate change. Scoped to five read-only routes (events,
  streams, deadletters, admin/mode, catalog) per product decision; every mutating route stays
  superuser-only. The catalog route's bare `apis.RequireSuperuserAuth()` is replaced with
  `authverify.RequireSuperuser` in the process, making it remote-verify-aware on a secondary like
  every other ops route already was. Not yet built: the dashboard's own nav/panels are not
  capability-aware, and role editing outside PocketBase's admin UI remains open.
- **Configurable default read-rule for `//@schema` collections**: `createCollection`
  always created a public-read collection with no way to ask for anything else. Adds a
  deployment-wide `--cqrsSchemaDefaultRule` flag and a per-collection `//@rule <collection>
  <value>` directive that overrides it. Writes stay write-guarded regardless; an already-existing
  collection's rule is never touched, since the new logic only runs the one time a collection is
  first created.
- **`schema import --lang go`**: `Domain.GenerateGo()` generates a decider/projection/reactor per
  aggregate, mirroring the JS generator's model, `Validate()`/`Warnings()` gate, and
  format-validated output. Conflicting `//@schema` field types across events are caught by
  `Warnings()` and resolved to one consistent Go type; a read model's triggering events are
  emitted as string literals rather than same-package Go constants, since `On` may legitimately
  name another aggregate's events. `--docs` and scenario-check output are explicit about what
  `--lang go` doesn't yet cover instead of silently doing nothing.
- **`--cqrsExternalCallerCollection` flag**: `gateway.Config.ExternalCallerCollection`
  shipped as a Go field in v0.8.0, but no stock binary could actually set it — found while wiring
  up pocketcqrs-extensions' service-account CLI. Mirrors `--cqrsAllowAnonymous`'s pattern: empty
  default, zero behavior change when unset.

### Fixed

- **A JSON-typed field read via `FindRecord`/`Query` reached JS unparsed**, silently
  corrupting a read-modify-write projection's own column on its second write cycle.
- **`command.now` was stamped with a space instead of a `T`**, breaking downstream
  date-time consumers; fixed at all four sites that produce the value, including both dry-run
  paths, so previews stay faithful to real behavior.
- **A failing consumer aborted the whole `RunOnce` pass**, starving every consumer registered
  after it — contradicting the function's own doc comment. The loop now continues past a
  failing consumer and aggregates failures via `errors.Join`.

## v0.8.0 — provenance, external-caller identity, and a CLI command that now tells you it failed

Deciders, reactors, and the gateway all gain ways to say who or what really stands behind a
command, and a longstanding CLI bug that hid failure behind a `0` exit code is fixed.

### Added

- **`Command.Provenance`** (Go) / `command.provenance` (JS): a sibling to `Actor` answering
  "did the causal chain behind this command cross a trust boundary" (e.g. a peer deployment,
  once federation exists), rather than "who/what issued it". Empty for everything the gateway
  and local reactors produce today; inherited by `reactors.Dispatch` from the causing event's
  own metadata the same way `correlationId` already propagates, so it survives however many
  local reaction hops separate a command from the event that actually caused it.
- **`gateway.Config.ExternalCallerCollection`**: when set, a caller authenticated against that
  PocketBase auth collection gets its commands' actor stamped as `extcall:<name>` instead of
  its raw record id, and may supply `Causation-Id`/`Correlation-Id` request headers merged into
  the resulting events' metadata. Gated to that one collection, not opened to every authenticated
  caller, since these feed ReactorFlows/the catalog explorer's display. `events/stats.go`'s
  `ReactorFlows` widens its `WHERE` clause to match an `extcall:%` actor prefix the same way it
  already matched `reactor:%`.

### Fixed

- **`schema import` now exits non-zero on refusal and no longer bootstraps a stray `pb_data/`**.
  Root cause: PocketBase's own `Execute()` discards `RootCmd.Execute()`'s return
  value, so a `RunE` error printed but never reached a non-zero exit; and bootstrap always ran
  before any subcommand's `RunE`, with no per-command opt-out. `schema import` is now
  short-circuited in `main()` before `pocketbase.New()`/`app.Start()` ever run, the same way
  `skill install` already was — no bootstrap, and a real exit code. `--dir`/`--dev` were always
  dead flags for this command; they're now rejected outright instead of silently accepted.
- **`events.OpenReadOnly` no longer forces `journal_mode(WAL)`** on a store it isn't allowed to
  write to.
- **The `extcall:`/`reactor:` empty-name fallback is now documented and pinned**, not silent: an
  `ExternalCallerCollection` record with no `name` field degrades to the raw record id as its
  actor. That was already the behaviour; it just wasn't stated as deliberate anywhere, or backed
  by a test.

## v0.7.0 — a working secondary, and an admin-route gap the fix itself left open

A logged-in user finally gets a working secondary. Since the multi-node flags
landed, no combination of them could deliver both halves: with auth
forwarding on, a secondary could not verify its own users' tokens for local
reads; with it off, a token from logging into a secondary was rejected by the
master the moment a write forwarded there. Same root cause both ways — the
token key material lives only in each node's own, never-replicated `data.db`.
Syncing secrets would not have fixed it (half the key is per-record and read
live on every check) and would have armed every secondary with the fleet's
signing authority besides.

### Added

- **`--cqrsVerifyAuth` — remote token verification with a bounded cache.**
  The master exposes `POST /api/cqrs/auth/verify`, a validity oracle running
  the same check it applies to its own requests; a secondary verifies bearer
  tokens there, materializes a local auth context from the answer, and
  caches the verdict for `--cqrsVerifyCacheTTL` (default `5m`, never past
  the token's own `exp`; SHA-256 of the token as the key — the raw token is
  never stored). No signing material ever leaves the master; a compromised
  secondary can forge nothing. Implies `--cqrsForwardAuth`: only
  master-minted tokens can verify remotely, and with verification in place,
  forwarding no longer breaks local reads — which was the only reason those
  flags were ever separate.
- **`--cqrsVerifyGrace`** — opt-in outage tolerance: serve expired verdicts
  for a bounded window while the master is unreachable. Off by default;
  without it, an expired verdict plus an unreachable master fails closed
  with `503` — not `401`, which would send users to a login flow that
  cannot work either while the master is down. The tradeoff is stated, not
  hidden: grace extends availability and the revocation lag by the same
  amount.

### Changed

- **The ops routes re-verify against the master on every request** on a
  verify-mode secondary — no cache, no grace. Their gate used to check the
  node-local `_superusers` table, which on a secondary is an unrelated
  table, not a replica; and an operator revoking a suspected-compromised
  admin token needs that to bite immediately, not after a TTL window.
- **`authforward` now forwards auth-collection reads too**, not only
  writes: `GET`/`HEAD` on an auth collection's records read the master's
  rows instead of the secondary's own local, divergent ones. `auth-methods`
  stays local as before.
- **Ops write routes on a secondary answer a clean `503`** ("read-only
  replica") instead of a generic `400` leaking the raw store error string —
  the same mapping the command gateway has always used.

### Fixed

- **Security: function-admin and reload routes now re-verify against the master too, not just the
  ops routes.** A codebase audit for undocumented gaps found that the "ops routes re-verify on
  every request" fix above only touched `ops.go`'s 8 routes, while `docs/reference/cli.md`
  generalized the claim to the whole `/admin/*` path. `functions_admin.go`'s 7 routes
  (push/read/delete function source, dry-run, scaffold) and `reload.go`'s 1 (hot reload) still
  bound the plain, cached gate — meaning a superuser token revoked at the master could still push
  and reload function code on a verify-mode secondary for up to `--cqrsVerifyCacheTTL`, or
  indefinitely through an outage with `--cqrsVerifyGrace` set. All 8 now re-verify fresh against
  the master too, matching the ops routes exactly.

### Docs

- `--cqrsVFS` now states plainly that it is a pass-through hook with no VFS/Litestream/LiteFS
  integration anywhere in this codebase, rather than describing it as "untested" — which wrongly
  implied a real mechanism existed. The multi-node section also now explicitly discourages
  substituting a raw NFS/SMB-mounted `events.db` as a shortcut: it runs in WAL mode, and SQLite's
  own documentation states WAL is not safe over network filesystems.

## v0.6.0 — the knowledge ships with the thing

Documentation tells you what exists. It does not stop you writing a projection that returns
rows instead of row ops and silently writes nothing forever, because you have to already
suspect the trap to go looking for the page about it. This release ships that knowledge as an
agent skill, and — because the ordinary way to use PocketCQRS is `go install`, with no clone
anywhere — puts it inside the binary so it reaches people who never see the repo.

### Added

- **An agent skill for building domains, and `pocketcqrs skill install` to get it.**
  `.claude/skills/pocketcqrs-domain/` covers the tiers, the reload loop and the mistakes
  that have each cost real time — a projection returning rows instead of row ops writing
  nothing forever, a reactor id that is not derived from its event, a schema change made
  outside the maintenance barrier.

  Claude Code finds `.claude/skills/` on its own if you cloned the repo. That misses the
  ordinary case: `go install` gives you a binary and no clone. So the skill is embedded in
  the binary too —

  ```sh
  pocketcqrs skill install                      # into ~/.claude/skills, every project
  pocketcqrs skill install --dir .claude/skills # into one project
  ```

  Files you have edited are left alone unless `--force`. Unlike every other subcommand this
  one does not bootstrap the app, so it will not leave a `pb_data/` behind in whatever
  directory you ran it from.

  The skill points at `docs/` rather than restating it: a second copy of reference material
  drifts from the first, which this project has now paid for twice.

### Changed

- Hot reload now calls `ReloadCachedCollections()` after reconciling `//@schema` collections.
  Reconcile's own saves already refresh PocketBase's cache, so this changes no behaviour
  today — it is here so that a collection created by a reload cannot come to depend on a
  dependency's internal side effect for being servable. No bug was demonstrated; the comment
  in `reload.go` says so plainly rather than implying one.

## v0.5.0 — a door to the outside, with bounds

Calling a third party is common enough that "install a second component" was
the wrong default for it — but an unbounded call from inside the process is a
blast radius nobody chose. This release adds the narrowest primitive that
makes the common case work: off unless asked for, one deployment-wide list of
permitted destinations, and every failure mode already bounded.

Nothing changes unless you pass a flag. Deciders and projections cannot reach
the network, and now cannot be given the ability by accident either.

### Added

- **Bounded outbound HTTP for event, cron and reactor functions**, behind
  `--cqrsAllowOutboundHTTP` (off by default). Calling a third party is common
  enough that "install a second component" was the wrong default for it, but
  an unbounded call from inside the process is a blast radius nobody chose.
  So the primitive is deliberately narrow, and every bound is enforced rather
  than documented:

  - a **deployment-wide** host allow-list from `--cqrsOutboundHost`
    (repeatable), checked before any I/O and before DNS. Global rather than
    per-function on purpose: function code is hot-reloadable with no
    code-review gate, so a per-function list would be written by whoever
    wrote the call. **An empty list permits nothing.**
  - the **resolved IP** is re-checked at dial time, so a hostile resolver
    cannot aim an allow-listed name at loopback or at `169.254.169.254`.
    Link-local is refused with no override; loopback and private ranges need
    `--cqrsAllowPrivateOutbound` (dev and internal services).
  - redirects are **never followed** — a 3xx would otherwise walk a call
    straight off the allow-list.
  - one attempt, no retry; failures dead-letter through the path effects and
    reactors already use, and the checkpoint still advances.
  - a process-wide in-flight cap (saturated ⇒ wait out your own deadline,
    then fail) and a response body cap that **errors rather than truncating**.

  **Deciders and projections never get it**, whatever the flags say. The
  binding is installed additively, on the permitted VMs only, so the purity
  invariant holds by construction rather than by remembering to subtract it;
  a regression test runs with the client installed and fails if any future
  edit moves the grant into the shared VM constructor.

  **`//@trigger http` functions do not get it either**, though they are
  effect-tier like `event` and `cron`. They are the only path driven by an
  inbound request: the consumer engine applies consumers serially, so
  consumer-driven outbound concurrency is bounded by the consumer count,
  while N simultaneous callers of `/api/fn/x` make N VMs each able to block
  on a third party. A route that needs a third party should record an event
  and let an effect or reactor make the call — durable and retryable, rather
  than tied to a request that may already have timed out.

  A dry run does not call out — it reports what would have been sent. The
  bounded client is also exported as the `outbound` Go package.

  *One limit worth knowing*: the 3s call deadline sits under the 5s function
  budget, so a single slow call fails as a catchable error rather than a VM
  interrupt. The budget is armed once per execution, though, so **two
  sequential slow calls still exhaust it**. And the budget cannot cut short a
  call already in flight — `vm.Interrupt` is delivered only when the VM
  regains control — so a function's worst-case wall clock is **5s + 3s**, not
  5s. Chain calls sparingly.

- `docs/go-guide.md`: **"Converting a domain from JS to Go"** — the JS→Go
  graduation path is a deliberate, supported progression (prototype in
  hot-reloadable JS, compile the proven domain once its rules settle) and no
  document described it. A per-tier table says which tiers are structural
  peers (decider, projection, reactor — both languages land on the same
  registry/engine) and which have no Go counterpart to port *to*: the effect
  tier's three triggers are named JS concepts only because a `.js` file has
  no other way to reach `Consumer` registration, the router or the cron
  scheduler. `docs/js-guide.md` links to it.

  It states the scope honestly: converting a decider is a rewrite, not a
  migration, and there is deliberately no JS→Go transpiler. A partial
  migration is caught rather than silent, because the registry already
  refuses a name collision between a JS and a Go decider.

- `docs/reference/cli.md`, `docs/reference/directives.md` and
  `docs/contributing.md` document the flags, the per-trigger binding surface
  and the rule this establishes: **an outward-facing boundary belongs to the
  operator at boot, not to the function.**

### Changed

- `docs/js-guide.md` said reactor `Math.random` seeding existed "because an
  at-least-once **replay** must decide the same thing twice". Reactors are
  not re-run on replay — `projection rebuild` replays into one named
  projection and there is no global replay. What the seeding actually guards
  is **crash-recovery redelivery**: the consumer engine runs `Apply` and then
  advances the checkpoint, so a crash between the two re-runs the reactor.
  Corrected, and the distinction now spelled out where it matters.

### Fixed

- **`docs/go-guide.md` told you to register your own Go domain in the
  example wiring**, which v0.4.0 had put behind `--tutorial`. It named
  `aggregates.RegisterAll` for deciders and `allProjections` for projections;
  both are gated (`main.go`, `projection_cmd.go:23`), so following the guide
  gave you a decider or projection that silently did not load without the
  tutorial flag. The guide now names the real call
  (`decider.Register(registry, ...)` at bootstrap) and says explicitly that
  the example wiring is example-only. `allProjections` was also cited as
  living in `main.go`; it is a method in `projection_cmd.go`.

## v0.4.0 — the platform ships empty

A framework should not create collections nobody asked for. Until now
`pocketcqrs` registered its own example domains unconditionally, so
installing the binary and running it gave you a `task` aggregate, an `order`
aggregate and three collections you never chose. They are teaching material,
and they are now opt-in.

Nothing was removed: everything still ships, `--tutorial` turns it on, and
the docs walk through it exactly as before.

### Changed

- **BREAKING: the example domains are opt-in.** PocketCQRS now boots empty.
  The `task` and `order` Go aggregates, their projections, the fulfillment
  saga and the `tasks`/`orders`/`order_lines` collection migrations register
  only under the new **`--tutorial`** flag. Installing the binary and running
  it no longer creates collections nobody asked for.

  *Migrating*: add `--tutorial` to any command that depended on them. An
  instance that already created those collections keeps them **and keeps
  their write-guard** — losing a protection silently would be worse than
  never having it — and boot logs a warning naming them. Because an
  unregistered migration is never *recorded* either, the switch works in both
  directions: turn the flag back on and the collections are created as
  before.

  Also: the names `task` and `order` are now free for your own JS deciders,
  which a colliding registration previously refused.

- **BREAKING: the example function files moved to `examples/pb_functions/`.**
  `pb_functions/` is now yours and is empty in git; `--functionsDir` still
  defaults to it. Copy what you want:
  `cp examples/pb_functions/*.js pb_functions/`. Serving straight out of
  `examples/` is deliberately not the documented path — the functions editor
  and the reload endpoint write into `functionsDir`, so pointing it at
  tracked files would dirty the tree on every save.

### Added

- `examples/pb_functions/task_completion_note.js`: a shipped JS reactor example.
  `TaskCompleted` (Go `task` aggregate) dispatches `CreateNote` (JS `note`
  aggregate) — the reactor tier previously had no runnable example in the
  shipped fixture set, only the abstract one in the directive reference.
  Wired into `getting-started.md`'s walkthrough. Documented in
  `docs/domains/task.md` and `docs/domains/note.md`.

### Fixed

- **`writeguard.Register` with an empty collection list denied every record
  write in the app** rather than none. PocketBase treats a tagged hook with
  no tags as matching every collection, so guarding nothing guarded
  everything — superuser creation included. Reachable before this release:
  `reload` re-registers the guard from the JS projections it just loaded, so
  the ordinary maintenance-on/reload/maintenance-off dance on an instance
  with no JS projections left every collection write-denied until restart.

- A latent race in the `TestScaffoldedSliceWorks` smoke test, which waited
  for the projected row to *exist* and then asserted a field the second
  event sets — so it raced the update and could report a merge bug that was
  not there. It now waits for the row's final state.

### Docs

- `docs/tutorial.md` boots with `--tutorial`, which its central lesson
  depends on: the walkthrough exists to show a generated `order.js`
  colliding with a Go `order` aggregate, and with nothing registered there
  is no collision to see. The point is generalised rather than tied to the
  examples — *any* Go aggregate registered at boot claims its name ahead of
  JS.
- `docs/getting-started.md` opens on the two-part opt-in (a flag for the Go
  domains, a copy for the JS files) and says plainly that a plain `serve` is
  an empty platform, which is the intended production shape.
- `examples/pb_functions/README.md` is new: what each example file is, and
  which of them need `--tutorial` (only `note.js` + `notes.js` stand alone).
- `--tutorial` documented in the CLI reference with both directions of the
  switch; `go-guide.md` and `contributing.md` corrected where they described
  example content as built-in.

Gates: `go vet` clean, `gofmt` clean, 164 unit tests / 16 packages, 16 smoke
tests, six browser probes.

```sh
go install github.com/jamestryand/pocketcqrs@v0.4.0
go install github.com/jamestryand/pocketcqrs/pocketcqrs-dashboard@v0.4.0
```

## v0.3.0 — M13 complete, then M14: EventModeling import/export and the reactor tier

Two milestones landed in this range: DASH.6 finished M13, then M14 built on
top of it. The tag annotation on `v0.3.0` covers only M14 — DASH.6 belongs to
this range too and is recorded here.

### Added

- **Domain scaffolder** (`scaffold` package, `POST /api/cqrs/admin/scaffold`,
  the dashboard's `/scaffold` wizard): generates a JS decider and JS
  projection from a description of a slice (aggregate, commands, payload
  fields, read model). Writes nothing — generated source goes through the
  same load check, dry run and save path as hand-written code. Built around
  an intermediate `scaffold.Domain` model shared with the M14 importer, so
  the wizard and the importer stay one generator, not two.
- **Declared-command surface**: `//@commands` (JS) and `Commands()` (Go)
  reach the catalog JSON, the catalog Markdown and the domain-doc skeleton's
  command table — the one part of a slice that leaves no trace in the log,
  so without this an export could not name a slice's commands at all.
- **JS reactor tier** (tier 4): `//@trigger reactor` + `//@dispatches`. A
  durable consumer mapping events to **commands**, dispatched through the
  decider registry rather than appended directly, so a reaction stays a
  decision that can be refused. Shares one dispatch implementation
  (`reactors.Dispatch`) with the Go `reactors` package. Activates in running
  mode (no schema, no maintenance barrier); checkpoints under
  `fn-reactor:<name>`, distinct from Go reactors' `reactor:<name>`, while
  stamping the same `reactor:<name>` metadata actor so catalog flow
  detection works for both. Originally named `//@trigger react` /
  `react(event)`; renamed to `reactor`/`reactTo` before the tag because the
  old name read as the React JS framework, which this project does not use.
- **`pocketcqrs schema import|export`** for eventmodelschema 2.0.0 documents.
  `import` maps a document (single file or split manifest) onto the same
  `scaffold.Domain` model the wizard uses, **runs the document's own
  scenarios** against the generated code rather than just reading them, and
  reports every decision taken on the document's behalf (untagged
  aggregates, synthesized swimlanes, lossy fields). `export` reconstructs a
  document from the running catalog, synthesizing the required-but-absent
  design-time pieces (a swimlane, a screen per screen-bearing slice, default
  status) rather than emitting an invalid one.
- **`//@produces <Command> <Event...>`**: records which command appends
  which events. `//@commands` and `//@handles` each named one side and
  nothing joined a pair, so an export previously had to widen every
  command's `eventIds` to its aggregate's whole event set. Contradictions
  across a file are refused at load; the scaffolder and importer emit it
  automatically, so generated code round-trips faithfully.
- `mode=reactor` dry run (`POST /api/cqrs/admin/dryrun`, `dryrun` CLI has no
  reactor subcommand yet, HTTP/dashboard only): replays matching history
  through `reactTo(event)` with no registry installed, so nothing can be
  dispatched even by accident.
- `mode=projection` accepts a supplied fixture with reads isolated from live
  collections — the two-step a `stateView` scenario needs (extend, then
  compare), rather than a read-modify-write projection answering from the
  real database about rows a fixture never described.

### Changed

- **A refused `decide` dry run is a verdict, not an error**: `DryRunDecide`
  now returns `*DecideDryRun{Produced, Rejected, Message}`, and the HTTP/CLI
  dry run reports a refusal as `200`/`{ok:false, rejected:true, message}`
  (CLI: prints the refusal, exits `0`) instead of a bare error. The status
  reports whether the simulation ran, not the verdict — the same shape
  already used for a failed dead-letter retry.
- `scaffold.Command.Event string` → `Events []Event`: a command may record
  several events (the model records **what can result**, not how the result
  is chosen — that's `decide()`'s job). Event payloads are explicit per
  event and never inherited from the command; `NoFields` says "this event
  genuinely carries nothing" so it can't be confused with "unspecified".
  `Warnings()` reports what a description left undecided alongside
  `Validate()`.
- Domain scenarios are **run**, not just read: importing a document executes
  its given/when/then against the code it just generated. Caught two bugs in
  the importer itself (a fixed fixture stream id; foreign trigger events
  seeded onto the wrong stream) and one real mapping bug (a
  cross-aggregate automation opens a new stream per trigger, so its command
  is a create).

### Housekeeping

- Module path lowercased: `github.com/JamesTryand/pocketcqrs` →
  `github.com/jamestryand/pocketcqrs` (the module proxy escapes the
  uppercase account name and Go tooling handles it badly).
- `testdata/eventmodelschema/` vendors both eventmodelschema documents and
  worked examples, pinned by hash in `PROVENANCE.md` — the round-trip loss
  test needs a real document, and a scratch clone doesn't survive between
  sessions. Tracking eventmodelschema **2.0.0** as of this release.

Gates: `go vet` clean, `gofmt` clean, 164 unit tests / 16 packages, 12 smoke
tests, six browser probes.

```sh
go install github.com/jamestryand/pocketcqrs@v0.3.0
go install github.com/jamestryand/pocketcqrs/pocketcqrs-dashboard@v0.3.0
```

## v0.2.0 — the ops dashboard becomes operational

Everything since v0.1.0. The platform was complete at v0.1.0; this release
is about operating it: **DASH.3** (browse), **DASH.4** (act), **DASH.5**
(edit), plus hardening the gates that caught the worst bugs along the way.

### Added

- **DASH.3 — browsing**: bidirectional event feed (position-based paging,
  never an offset — positions are `AUTOINCREMENT` and burn on conflict
  retries), the catalog explorer drawn in event-modeling notation
  (events/read models/aggregates/consumers as distinct node shapes, reactor
  flows as dashed edges **observed in the log**, not declared).
- **DASH.4 — acting**: a System page (maintenance barrier + hot reload with
  its report), dead-letter retry/dismiss/retry-all, htmx polling for live
  tables with out-of-band updates for figures outside them, and
  `docs/consuming.md` (three deployment patterns with Caddyfiles). A failed
  retry is a `200`, not a `4xx` — a poison event staying poison is the
  ordinary case, and the UI has to tell it from a broken endpoint.
- **DASH.5 — the function editor**: `GET|PUT|DELETE
  /api/cqrs/admin/functions[/{name}]` and `POST /api/cqrs/admin/dryrun`,
  with a CodeMirror editor UI over them — edit, dry run against real
  history, save, activate through the barrier. A write is refused unless
  the source loads (reloads are all-or-nothing, so one bad save would block
  every later reload including the fix); a save keeps the replaced version
  and offers **Load previous version**.
- **Hardened gates**: a `smoke` build-tag suite that builds both binaries
  and drives them over real HTTP (now in CI, with server logs attached to
  failures), the browser probes checked in and made self-sufficient (each
  installs its own fixtures through the admin API rather than depending on
  a hand-prepared instance), and a `gofmt` CI check.

### Fixed

- A projection returning plain objects instead of row ops wrote nothing,
  forever, unlogged; `normalizeOps` now counts what it discards and the dry
  run reports it, so a mistake gets named instead of inferred from a zero.
- A cron+projection file silently dropped its cron trigger — pinned by a
  test as decided behavior (single-purpose means single-purpose), not
  deferred again.
- A function save was a bare overwrite with no undo.

Gates: `go vet` clean, **123 unit tests / 14 packages**, 11 smoke tests, five
checked-in browser probes — verified at the actual `v0.2.0` commit
(`9ccb5d3`). DASH.6 (domain scaffolder, declared-command surface), which
landed two commits later at `dcc6d14`/`34c2296`, is **not** part of this
release — see the `v0.3.0` entry above.

```sh
go install github.com/jamestryand/pocketcqrs@v0.2.0
go install github.com/jamestryand/pocketcqrs/pocketcqrs-dashboard@v0.2.0
```

## v0.1.0 — M1–M11 platform, M12/DASH.0–2 ops dashboard skeleton

The write side, the read side, the FaaS runtime, and domain packs — the
whole platform — plus the first two steps of the ops dashboard.

### Added

- **M1 — the vertical slice**: event store (`events.db`, separate from
  PocketBase's `data.db`), the decider core
  (`InitialState`/`Decide`/`Evolve`), the `task` aggregate, and the command
  gateway (`POST /api/cqrs/{aggregate}/{id}/{command}`).
- **M2 — hardening the gateway and the runtime**: auth required on commands
  by default, actor stamped into event metadata (M2.1); a generalized
  checkpointed-consumer engine for durable, at-least-once consumption
  (M2.2); HTTP-triggered functions and read-only query bindings (M2.3–2.4);
  `projection rebuild` (wipe + checkpoint reset + replay) (M2.5).
- **M3 — projections and sagas**: the `order` aggregate, reactor (saga)
  infrastructure and the fulfillment saga (M3.1); JS projections with
  `//@schema` directives and boot-time additive reconciliation (M3.2).
- **M4 — JS deciders** (tier 3): a neutered VM (no `Date`, no `Math.random`,
  no `pb`), event versioning and `//@transform` upcasters.
- **M5 — cron-triggered functions** (`//@trigger cron`) via PocketBase's
  cron service.
- **M6 — the dead-letter queue** for failed function deliveries, plus the
  `deadletter` CLI.
- **M7 — the dry-run harness CLI**: `extract`/`decider`/`decide`/
  `projection`, running candidate code against real history without
  appending anything.
- **M8 — schema and reload depth**: `--cqrsStrictBoot` (M8.1), relation-typed
  schema fields for JS projections (M8.2), multi-collection JS projections —
  repeated `//@schema` per file (M8.3), store-level upcasting so transforms
  apply once at the read path for every consumer (M8.4), hot reload +
  maintenance mode, the ordering barrier between them (M8.5).
- **M9 — the docs tree**: getting-started, Go/JS guides, references, and the
  domain-doc convention.
- **M10 — the platform catalog**: introspection package, CLI, and JSON
  endpoint.
- **M11 — domain packs**: export/import CLI and the extending-over-time
  guide.
- **M12/DASH.1–2 — the ops dashboard begins**: the operational API (log
  feed, streams, dead letters, admin mode), and the `pocketcqrs-dashboard`
  binary skeleton (a second `embed.FS`-based binary, vendored assets, no
  CDN dependency).

### Housekeeping

- Canonical module path set to `github.com/JamesTryand/pocketcqrs` (later
  lowercased in v0.3.0's range).
- CI: `go vet` + build + test on Ubuntu and Windows.

```sh
go install github.com/jamestryand/pocketcqrs@v0.1.0
go install github.com/jamestryand/pocketcqrs/pocketcqrs-dashboard@v0.1.0
```
