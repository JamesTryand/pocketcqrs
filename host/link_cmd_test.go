package host

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The same four files are dotnetcqrs's test data (Codegen/TestData/link-*):
// link-messages.json is what both runtimes send for the same model and what
// both accept, so a link may have either runtime at either end.
const linkData = "../emschema/testdata/link/"

func runLink(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newSchemaLinkCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append(args, "--architecture", linkData+"link-library.architecture.json"))
	err := cmd.Execute()
	return out.String(), err
}

func readJSON(t *testing.T, path string) (v []map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The messages are what the sender's code records, less what it doesn't
// publish (the joining's note).
func TestLinkSendWritesWhatTheSenderPublishes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sent.json")
	out, err := runLink(t, "send", linkData+"link-members.json", "--out", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got, want := readJSON(t, path), readJSON(t, linkData+"link-messages.json")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sent\n%v\nwant\n%v", got, want)
	}
}

func TestLinkReceiveAcceptsThem(t *testing.T) {
	out, err := runLink(t, "receive", linkData+"link-lending.json", "--in", linkData+"link-messages.json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"records BorrowerRegistered", "records BorrowerMoved", "2 check(s), 0 failed"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q:\n%s", want, out)
		}
	}
}

// Each of these reaches a receiver in production as a dead letter, a refusal
// or, in a JS decider, a wrong value nobody notices.
func TestLinkReceiveRefusesAWrongMessage(t *testing.T) {
	for _, c := range []struct {
		name, want string
		change     func(m, data map[string]any)
	}{
		{"a wrong type", "visits is a integer, not a string", func(_, d map[string]any) { d["visits"] = "3" }},
		{"not a whole number", "visits is a integer, not the number 1.5", func(_, d map[string]any) { d["visits"] = 1.5 }},
		{"a wrong type inside a list", "cards[0].kind is a string, not the number 1",
			func(_, d map[string]any) { d["cards"].([]any)[0].(map[string]any)["kind"] = 1 }},
		{"a missing field", "branchId is required", func(_, d map[string]any) { delete(d, "branchId") }},
		{"another version", "reads v1", func(m, _ map[string]any) { m["version"] = 2 }},
		{"nowhere to go", "every message was dropped", func(_, d map[string]any) { delete(d, "memberId") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			msgs := readJSON(t, linkData+"link-messages.json")[:1]
			c.change(msgs[0], msgs[0]["data"].(map[string]any))
			raw, _ := json.Marshal(msgs)
			path := filepath.Join(t.TempDir(), "in.json")
			if err := os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := runLink(t, "receive", linkData+"link-lending.json", "--in", path)
			if err == nil || !strings.Contains(out, c.want) {
				t.Errorf("err=%v, want %q\n%s", err, c.want, out)
			}
		})
	}
}

// A check that checked nothing fails, never passes.
func TestLinkRefusesToCheckNothing(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(empty, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		want string
		args []string
	}{
		{"no edge \"nope\"", []string{"receive", linkData + "link-lending.json", "--in", empty, "--edge", "nope"}},
		{"none of the 0 message(s)", []string{"receive", linkData + "link-lending.json", "--in", empty}},
		{"no message for it", []string{"receive", linkData + "link-lending.json", "--in", empty, "--edge", "member-becomes-borrower"}},
		{"no internal edge out of", []string{"send", linkData + "link-lending.json", "--out", empty}},
	} {
		out, err := runLink(t, c.args...)
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%v: err=%v, want %q\n%s", c.args, err, c.want, out)
		}
	}
}
