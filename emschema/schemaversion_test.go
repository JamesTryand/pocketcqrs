package emschema

import (
	"encoding/json"
	"testing"
)

// SchemaVersion is the embedded schema copy's own default, so an export
// declares the generation the import checks against. The mark stayed at
// 6.2.0 while the copy was 6.3.0 (hub LATER, found 2026-12-05), and at 6.4.0
// when the release harness's bump brought 6.4.1: a bump moves the copy, and
// this test then names the mark to move with it.
func TestSchemaVersionIsTheCopysDefault(t *testing.T) {
	var s struct {
		Properties struct {
			Version struct {
				Default string `json:"default"`
			} `json:"eventModelingSchemaVersion"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(embeddedSchema, &s); err != nil {
		t.Fatal(err)
	}
	if s.Properties.Version.Default != SchemaVersion {
		t.Fatalf("the embedded schema's default is %q, SchemaVersion %q: move the mark with the copy", s.Properties.Version.Default, SchemaVersion)
	}
}
