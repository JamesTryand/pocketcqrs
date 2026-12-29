package cmdauth

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Request is what a command sent from outside must carry, as its document
// says: every field it neither calls optional nor shows accepted without,
// and, in its id field, the id it is sent to. The gateway refuses any other
// request before it is decided (400), so no event is recorded with a hole in
// it, or naming somebody else's stream.
//
// It is for requests from outside only. What the program sends itself (a
// reaction, a link, an in-process call out's answer), and what its own caller of outside
// services sends over HTTP (gateway.Config.ExternalCallerCollection), has nobody to hand a refusal back to,
// and refusing one would lose what already happened, so it is decided as it
// comes.
//
// Its JSON is what an //@request line carries.
type Request struct {
	// ID is the field holding the id of the stream the command is sent to.
	ID string `json:"id,omitempty"`
	// Needs are the fields it cannot be without.
	Needs []string `json:"needs,omitempty"`
}

// Asks reports whether r asks for anything at all.
func (r Request) Asks() bool { return r.ID != "" || len(r.Needs) > 0 }

// Refusal says what is wrong with a payload sent to the stream id, or "" for
// nothing. A field is missing when it is not there under its own name, or is
// null; empty words are a value, for the command's own rules to refuse in
// their own words.
func (r Request) Refusal(id string, payload []byte) string {
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	var says map[string]json.RawMessage
	if err := json.Unmarshal(payload, &says); err != nil || says == nil {
		return "the command body must be one JSON object"
	}
	var missing []string
	for _, f := range r.Needs {
		_, there := says[f]
		for name, v := range says { // whatever its capitals, as for the id below
			there = there && !(strings.EqualFold(name, f) && string(v) == "null")
		}
		if !there {
			missing = append(missing, fmt.Sprintf("%q", f))
		}
	}
	if len(missing) > 0 {
		return "the command is missing " + strings.Join(missing, ", ")
	}
	if r.ID == "" {
		return ""
	}
	// whatever its capitals: Go reads a field by any spelling, so a second one
	// would be the one decided on
	wrong := ""
	for name, v := range says {
		if !strings.EqualFold(name, r.ID) || string(v) == "null" {
			continue
		}
		var is any
		// an id that is a number is written bare
		if json.Unmarshal(v, &is) != nil || is != any(id) && string(v) != id {
			if wrong == "" || name < wrong {
				wrong = name
			}
		}
	}
	if wrong != "" {
		return fmt.Sprintf("the command's %q is not the id it was sent to", wrong)
	}
	return ""
}

// DecodeRequest reads the JSON of an //@request directive strictly, as
// DecodePolicy does.
func DecodeRequest(raw string) (Request, error) {
	var r Request
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Request{}, err
	}
	if dec.More() {
		return Request{}, fmt.Errorf("trailing text after the request")
	}
	if !r.Asks() {
		return Request{}, fmt.Errorf("it asks for nothing")
	}
	return r, nil
}

// Encode is r as the JSON an //@request directive carries.
func (r Request) Encode() (string, error) {
	b, err := json.Marshal(r)
	return string(b), err
}
