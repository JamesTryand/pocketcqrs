package emschema

import (
	"regexp"
	"testing"
)

// SchemaVersion is read from the embedded schema copy's own default (from
// v0.39.0), so an export declares the generation the import checks against,
// and a bump of the copy moves it. It replaced a constant that stayed behind
// its copy twice (hub LATER, found 2026-12-05 and at 6.4.1). What is left to
// check is that the read gives a version.
func TestSchemaVersionIsReadFromTheCopy(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(SchemaVersion) {
		t.Fatalf("SchemaVersion %q, read from the embedded schema's default, is not a version", SchemaVersion)
	}
}
