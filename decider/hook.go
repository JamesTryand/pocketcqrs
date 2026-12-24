package decider

// hookRefusal carries a hand-written hook's refusal out of the hook, to the
// generated decider that called it. Its own type, so nothing else that panics
// is taken for one.
type hookRefusal struct{ err error }

// RefuseFromHook ends a hand-written hook (a "hand" condition or a repeated
// event, in <aggregate>_hand.go) by refusing the command: the hook's own
// return value cannot say so. err is what the sender is told: a plain error
// carrying the message, or Refuse or Forbidden for a refusal with a reason or
// a 403. Nothing is recorded. A nil err does nothing, so a check that returns
// an error can be passed straight in.
//
// Call it only from a hook, on the goroutine the hook was called on. A Decide
// written by hand returns its error instead.
func RefuseFromHook(err error) {
	if err != nil {
		panic(hookRefusal{err})
	}
}

// CatchHookRefusal is deferred by a generated Decide whose commands call
// hooks: it turns RefuseFromHook's refusal into the error Decide returns. Any
// other panic goes on.
func CatchHookRefusal(refused *error) {
	switch p := recover().(type) {
	case nil:
	case hookRefusal:
		*refused = p.err
	default:
		panic(p)
	}
}
