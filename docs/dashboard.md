# The ops dashboard

`pocketcqrs-dashboard` is a second binary that browses and operates a running
PocketCQRS instance. It consumes the **public HTTP API only** — it imports no
pocketcqrs package and keeps its own copy of the JSON shapes — so everything
it does, your own tooling can do. That is deliberate: the operational API is
the deliverable, and the dashboard is the proof that it is genuinely usable
from outside.

```sh
go install github.com/jamestryand/pocketcqrs/pocketcqrs-dashboard@latest
pocketcqrs-dashboard --backend http://127.0.0.1:8090 --listen 127.0.0.1:8091
```

Sign in with a PocketBase **superuser**. The token is held in an `HttpOnly`
cookie and used server-to-server; the browser never talks to the backend
directly, so there is no CORS to configure and no token in client JavaScript.
For deployment topologies (same-origin, reverse proxy, in-process) see
[consuming](consuming.md).

The binary is self-contained: Web Awesome, htmx, cytoscape and CodeMirror are
vendored and served from the executable. No CDN, no network access beyond
your backend.

## Overview

The mode banner, five totals, and a **catalog explorer** drawn in
event-modeling notation: events are orange post-it nodes, read models green
rectangles, aggregates neutral rectangles, consumers ellipses (dashed for
reactors), and dashed edges are reactor flows **observed in the log**, not
declared anywhere. Blue is reserved for commands (M13) and screens are not
modelled yet, which the legend says.

The banner and totals refresh themselves every couple of seconds. The graph
does not: laying it out again would be wasteful and would throw away whatever
node you had selected.

## Aggregates → streams → events

`Aggregates` lists what is registered, where each came from (Go or JS), and
the event types each has **actually emitted**, with counts — empirical, from
the log, not from a declaration. Drill into an aggregate for its streams, and
into a stream for its events as a vertical post-it timeline with payload and
metadata behind a disclosure.

## Events

The whole log with filters (aggregate, type, page size) and bidirectional
paging. Positions are `AUTOINCREMENT` and conflict retries burn values, so
never read a position as a count.

This page does **not** poll, unlike the consumer table. An unbounded page is
the *start* of the log, so a timer would re-fetch the same oldest rows
forever; `Newer` is the live control here.

## Consumers

Every checkpointed consumer — Go projections, JS projections, reactors and
effect functions alike — with its checkpoint and how far behind it is.
Behind-by is measured against the **head of the log**
(`totals.maxPosition − checkpoint`), never against an event count.

A projection's row has **Rebuild**. It records a rebuild request with the
backend, the same as `pocketcqrs projection rebuild`; the backend's own engine
wipes the projection and replays the log on its next pass, so you see the row's
checkpoint drop and catch up again. Its read model is partial meanwhile.
Reactors and effect functions have no rebuild: replaying them would act on the
world again.

Below it, the dead-letter queue: failed effect-function deliveries, and
reactions that kept failing for any reason but their target's refusal
(v0.41.0), captured with their whole event envelope. The checkpoint still
advances, so a poison message never blocks the log.

- **Retry** re-delivers through the **current** code: an effect function's
  letter through the function, a reactor's (`reactor:` or `fn-reactor:`)
  through the reactor. Fix the cause (the function on the Functions page, or
  what the reaction failed on), then retry, oldest first.
- **Dismiss** resolves a letter without re-delivering it.
- A retry that fails again is a *result*, not an error: the row stays pending
  with another attempt recorded and the new failure text.

The checkpoint table is live; the dead-letter table is not, because its rows
hold disclosures you open while diagnosing and a refresh would close them.
The pending count in its header is live, so a new arrival still announces
itself.

## Functions

The function editor: the files in the backend's functions directory, what
each one declares (as the loader reads it, not guessed from the name), and an
editor over the selected file.

The workflow the page is built around:

1. **Edit** — CodeMirror over a plain `<textarea>`; with scripting off you
   get the textarea and no highlighting, and everything still works.
2. **Dry run** — folds the candidate over real history without appending
   events or touching collections. For deciders it applies the same gate a
   reload applies, so passing means *a reload would accept this*. Naming a
   command instead reports the events that command **would** append.
3. **Save** — writes the file. A save is refused outright if the source does
   not parse or compile: reloads are all-or-nothing, so an unloadable file
   would abort every later reload including the one that fixes it. The
   replaced version is kept, and **Load previous version** brings it back
   into the editor.
4. **Reload** — on the System page. Saving is not activating.

A file marked **unreadable** in the list is blocking every reload until it is
fixed or deleted; that is why it is listed rather than hidden.

## Scaffold

`describe → generate → dry run → save`. A wizard over the domain scaffolder
(`scaffold.Domain`, the same intermediate model `pocketcqrs schema import`
maps EventModeling documents onto): name the aggregate, up to four
commands with the event each records and its payload fields, mark the
**create**, optionally describe one read model.

Submitting **writes nothing**. It generates a JS decider (and a JS
projection, if a read model was described), dry-runs each generated file
against the live log, and shows the source plus the dry-run result inline —
a generator bug surfaces here, not at save time. **Open in the editor**
carries the generated source into the Functions page through the same
dry-run-then-save path as hand-written code; nothing is live until you save
there and reload behind the maintenance barrier.

The "event it records" field takes a comma-separated list
(`PaymentAccepted, PaymentRefused`), because the underlying model allows a
command to resolve one of several ways and a form that only took one name
would make that capability unreachable from the wizard. This is what the
**warnings** callout is for: whenever a command names more than one event,
the response still generates runnable code (the first event, by default)
and lists what still needs a human decision — which event actually applies,
and when — in the same words the generated file's own comment uses.

## System

The mode barrier and hot reload, on one page because the barrier is an
ordering rule between them:

> maintenance on → reload → maintenance off

- **Effect, HTTP and cron** functions reload in any mode — they declare no
  schema.
- **JS projection schemas and JS deciders** reload only in maintenance.
  Reloading them while running is not refused, it is *skipped*, and the
  report says so.
- Deciders are re-validated against real streams on the way in; a refusal
  keeps the previous code serving.

The reload report is rendered rather than redirected away — it is the result
of the action, and a redirect would discard it.

While in maintenance the gateway rejects domain commands with `503`. The mode
is persisted in `events.db`, so a system left in maintenance stays there
across a restart.

## What it deliberately does not do

- **Edit records.** Projection-owned collections are write-guarded for
  everyone; corrections are commands. Plain collections stay in the
  PocketBase admin UI, which the header links to rather than duplicating.
- **Design collections.** Guarded collections derive from `//@schema`
  directives; the editor changes the directive, not the table.
- **Replace the PocketBase admin UI.** Different job, no fork.

## Checking it after a change

Two gates, both in the repo:

```sh
go test -tags=smoke ./smoke/          # the whole platform over HTTP, incl. the dashboard
cd pocketcqrs-dashboard/probe && npm install && node components.mjs
```

The [browser probes](../pocketcqrs-dashboard/probe/README.md) cover what HTTP
assertions cannot see: whether components actually upgraded, whether polling
fires, whether an editor writes through to the field that is submitted. Each
one exists because it caught a defect every other gate passed.
