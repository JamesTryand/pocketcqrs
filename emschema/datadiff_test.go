package emschema

import "testing"

// TestEventDataComparison: each field a scenario's event names must equal
// what the code wrote; a field named null must be unset (left out, or null);
// a field it does not name is not compared.
func TestEventDataComparison(t *testing.T) {
	for _, c := range []struct {
		want, got string
		match     bool
	}{
		{`{"a":"x"}`, `{"a":"x","b":"y"}`, true},
		{`{"a":"x"}`, `{"a":"z"}`, false},
		{`{"a":"x"}`, `{}`, false},
		{`{"a":null}`, `{}`, true},
		{`{"a":null}`, `{"a":null}`, true},
		{`{"a":null}`, `{"a":""}`, false},
		{`{"a":""}`, `{}`, false},
	} {
		if got := subsetDiff([]byte(c.want), []byte(c.got)) == ""; got != c.match {
			t.Errorf("subsetDiff(%s, %s) match=%v, want %v", c.want, c.got, got, c.match)
		}
	}
}
