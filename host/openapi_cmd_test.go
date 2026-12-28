package host

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const openAPIExample = "../testdata/eventmodelschema/examples/refusals.json"

func runOpenAPI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newSchemaOpenAPICommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// Without --out it is the document and nothing else, so it can be piped.
func TestSchemaOpenAPIWritesTheSameToStandardOutputAndAFile(t *testing.T) {
	printed, err := runOpenAPI(t, openAPIExample, "--lang", "go")
	if err != nil {
		t.Fatalf("%v\n%s", err, printed)
	}
	if !json.Valid([]byte(printed)) {
		t.Fatalf("not JSON alone:\n%.300s", printed)
	}
	path := filepath.Join(t.TempDir(), "openapi.json")
	for range 2 { // the second replaces the first
		if out, err := runOpenAPI(t, openAPIExample, "--lang", "go", "--out", path); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != printed {
		t.Error("the file and standard output differ")
	}
}
