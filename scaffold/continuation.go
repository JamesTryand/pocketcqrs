package scaffold

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
)

// continuations are the commands that open a stream continuing another and
// the events that carry one forward, each with the field naming the other
// stream (eventmodelschema 6.6.0). Both empty: nothing extra is generated.
func (d Domain) continuations() (continues, carries map[string]string) {
	continues, carries = map[string]string{}, map[string]string{}
	for _, c := range d.Commands {
		for _, e := range c.Events {
			if e.Continues != "" {
				continues[c.Name] = e.Continues
			}
			if e.CarriesTo != "" {
				carries[e.Name] = e.CarriesTo
			}
		}
	}
	return continues, carries
}

func sortedNames(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }

// stateVersionMark stands where the state version goes until the code it is
// taken from has been written.
const stateVersionMark = "STATE-VERSION"

// markStateVersion puts the version of the fold into src: a hash of the
// generated code that makes the state. A state made by any other code is then
// never read, whatever changed it, the generator included; a change to a rule
// alone leaves it as it was.
func markStateVersion(src string, fold ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(fold, "\n")))
	return strings.Replace(src, stateVersionMark, hex.EncodeToString(sum[:8]), 1)
}
