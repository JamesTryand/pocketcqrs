package authorize

import (
	"strings"

	"github.com/jamestryand/pocketcqrs/cmdauth"
)

// Requests is gateway.Config.Request for the stock server and a program of
// your own: what each command must carry, from the JavaScript deciders'
// //@request lines (live, swapped by a reload) and the compiled-in domains'
// documents (fixed). A command in neither is not checked.
func Requests(live *cmdauth.Live, fixed map[Key]cmdauth.Request) func(aggregate, command, id string, payload []byte) string {
	return func(aggregate, command, id string, payload []byte) string {
		tables := []map[Key]cmdauth.Request{fixed}
		if live != nil {
			tables = append(tables, live.Requests())
		}
		for _, table := range tables {
			if r, ok := table[Key{Aggregate: aggregate, Command: command}]; ok {
				return r.Refusal(id, payload)
			}
		}
		// whatever the spelling, as StockWith finds a policy
		for _, table := range tables {
			for k, r := range table {
				if strings.EqualFold(k.Aggregate, aggregate) && strings.EqualFold(k.Command, command) {
					return r.Refusal(id, payload)
				}
			}
		}
		return ""
	}
}
