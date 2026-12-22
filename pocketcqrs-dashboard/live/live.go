// Package live holds the dashboard's live trigger, the one value its pages, its fragments and the smoke suite must
// agree on. The dashboard is a main package, which the smoke suite cannot import, so the value lives here and both
// import it (the v0.38.0 retrospective: the smoke suite's copy had drifted from the dashboard's).
package live

// Trigger is the hx-trigger of every self-refreshing panel, held in one place so a page and the fragment that
// replaces it cannot disagree. Since v0.37.0 (venture-overview hub QUESTIONS CZ item 4) it is an event, not an
// interval: the page follows GET /live/catalog, which relays the backend's catalog live route, and each push fires
// `changed` on the body, so a panel reads again only when the engine has moved. Before, every panel read every 2
// seconds whatever happened (polling: cqrs-patterns rule 11). What follows was the reasoning for that interval:
//
// Both live panels are catalog-backed, and the catalog re-derives its log
// statistics on each call, so this is deliberately one dial rather than a
// per-panel guess — measured at ~4ms per fragment (dashboard + backend round
// trip, 20 requests) on the DASH.4 smoke instance, which two seconds carries
// comfortably. htmx 4 has no "stop polling" status code (2.x's 286 is
// gone from the 4.0.0-beta6 build): polling stops because the swapped-in
// element carries no hx-trigger, which is why every polled fragment renders
// its own trigger attributes.
const Trigger = "changed from:body"
