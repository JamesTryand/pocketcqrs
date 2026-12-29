package cmdauth

import "testing"

// The table both frameworks keep (dotnetcqrs: CommandRequestsTests): what a
// request from outside must carry, one row for each way it can be wrong.
func TestARequestCarriesWhatItsCommandNeeds(t *testing.T) {
	buy := Request{ID: "purchaseId", Needs: []string{"purchaseId", "offeringId"}}
	for _, c := range []struct{ name, payload, want string }{
		{"all of it", `{"purchaseId":"p1","offeringId":"o1"}`, ""},
		{"an optional field, or one nobody declared, is no matter", `{"purchaseId":"p1","offeringId":"o1","note":"x"}`, ""},
		{"empty words are the rules' to refuse, in their own words", `{"purchaseId":"p1","offeringId":""}`, ""},
		{"another type is the decider's to refuse, as before", `{"purchaseId":"p1","offeringId":7}`, ""},
		{"no and nothing are values", `{"purchaseId":"p1","offeringId":false}`, ""},
		{"a field left out", `{"purchaseId":"p1"}`, `the command is missing "offeringId"`},
		{"a field set to nothing", `{"purchaseId":"p1","offeringId":null}`, `the command is missing "offeringId"`},
		{"a field under another spelling", `{"purchaseId":"p1","OfferingId":"o1"}`, `the command is missing "offeringId"`},
		{"the id left out", `{"offeringId":"o1"}`, `the command is missing "purchaseId"`},
		{"both left out", `{}`, `the command is missing "purchaseId", "offeringId"`},
		{"no body at all", ``, `the command is missing "purchaseId", "offeringId"`},
		{"another's id", `{"purchaseId":"p2","offeringId":"o1"}`, `the command's "purchaseId" is not the id it was sent to`},
		{"an empty id", `{"purchaseId":"","offeringId":"o1"}`, `the command's "purchaseId" is not the id it was sent to`},
		{"an id that is not words", `{"purchaseId":1,"offeringId":"o1"}`, `the command's "purchaseId" is not the id it was sent to`},
		// Go reads a field whatever its capitals, so a second spelling would be the one decided on
		{"another's id under a second spelling", `{"purchaseId":"p1","PurchaseID":"p2","offeringId":"o1"}`, `the command's "PurchaseID" is not the id it was sent to`},
		{"nothing under a second spelling", `{"purchaseId":"p1","offeringId":"o1","OfferingId":null}`, `the command is missing "offeringId"`},
		{"the id twice: the last is the one decided on", `{"purchaseId":"p2","purchaseId":"p1","offeringId":"o1"}`, ""},
		{"not an object", `["p1"]`, "the command body must be one JSON object"},
	} {
		if got := buy.Refusal("p1", []byte(c.payload)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	// an id the document calls a number is the number in the address
	for payload, fine := range map[string]bool{`{"parcelId":7}`: true, `{"parcelId":"7"}`: true, `{"parcelId":8}`: false} {
		if got := (Request{ID: "parcelId"}).Refusal("7", []byte(payload)); (got == "") != fine {
			t.Errorf("%s sent to 7: %q", payload, got)
		}
	}
	// an id the document calls optional may be left out, never be another's
	if got := (Request{ID: "purchaseId"}).Refusal("p1", []byte(`{}`)); got != "" {
		t.Errorf("an optional id left out: %q", got)
	}
	if got := (Request{ID: "purchaseId"}).Refusal("p1", []byte(`{"purchaseId":"p2"}`)); got == "" {
		t.Error("an optional id that is another's was let through")
	}
}
