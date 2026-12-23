package emschema

import (
	"fmt"
	"strings"
)

// SelectScenarios is doc with only the named scenarios left: those of the
// slice, or the scenario, or that scenario of that slice. Each is named by its
// id or its exact name; empty means any. Every slice stays, so the rest of the
// document means what it did: map the whole document first, then select.
//
// Naming nothing the document has is an error, never an empty run: a check
// that ran no scenario must not look like one that passed.
func SelectScenarios(doc *Document, slice, scenario string) (*Document, error) {
	if slice == "" && scenario == "" {
		return doc, nil
	}
	selected := *doc
	selected.Slices = make([]Slice, len(doc.Slices))
	sliceFound, found := false, 0
	var have []string
	for i, s := range doc.Slices {
		all := s.Scenarios
		s.Scenarios = nil
		if slice == "" || s.ID == slice || s.Name == slice {
			sliceFound = true
			for _, sc := range all {
				have = append(have, sc.ID)
				if scenario == "" || sc.ID == scenario || sc.Name == scenario {
					s.Scenarios = append(s.Scenarios, sc)
					found++
				}
			}
		}
		selected.Slices[i] = s
	}
	switch {
	case !sliceFound:
		return nil, fmt.Errorf("the document has no slice %q", slice)
	case found > 0:
		return &selected, nil
	case scenario == "":
		return nil, fmt.Errorf("slice %q has no scenarios", slice)
	case slice == "":
		return nil, fmt.Errorf("the document has no scenario %q", scenario)
	default:
		return nil, fmt.Errorf("slice %q has no scenario %q; it has: %s", slice, scenario, strings.Join(have, ", "))
	}
}
