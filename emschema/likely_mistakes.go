package emschema

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/scaffold"
)

// Mistakes a document can hold while every scenario in it passes. Each is
// visible in the document alone, and each is only a warning: the same shape is
// sometimes meant, and a scenario showing the case settles it.

// warnRowsUnderAnothersID: a read model with no rowKeyField keeps each row
// under the id of the stream the event is on. An event that carries the read
// model's id as an ordinary field, beside a different id of its own, is about
// that row and lands on another: the next such event takes the same row over.
func (m *mapper) warnRowsUnderAnothersID() {
	for _, id := range sortedKeys(m.doc.ReadModels) {
		rm := m.doc.ReadModels[id]
		if len(rm.RowKeyField) > 0 || rm.RowsPerListItem != nil || rm.Projection == ProjectionHand {
			continue
		}
		key := idField(rm.Fields)
		if key == "" {
			continue
		}
		rollups := rollupEvents(rm.Fields)
		var wrong []string
		own := ""
		for _, evID := range rm.BuiltFromEventIDs {
			fields := m.doc.Events[evID].Fields
			evKey := idField(fields)
			if rollups[evID] || evKey == "" || evKey == key || !hasField(fields, key) {
				continue
			}
			wrong, own = append(wrong, evID), evKey
		}
		if len(wrong) > 0 {
			m.rep.warnf("read model %q has a row per %q, but %s carries %q as a field and is recorded under %q: its row is "+
				"kept under %q, and the next such event there takes it over. If each %q is to have its own row, name it by both: "+
				"\"rowKeyField\": [%q,%q], and mark a new field of the read model's own with idAttribute to hold the key. Name it by "+
				"%q alone only if no two streams can carry the same one (say so in rowsSharedBecause): otherwise one takes over the other's row",
				id, key, strings.Join(wrong, ", "), key, own, own, key, own, key, key)
		}
	}
}

// warnAutomationOnlyStarts: an automation whose command only starts a stream,
// sent to a stream its event names but does not itself belong to, when another
// command starts the same kind of stream. If that one came first, this command
// is refused as "already exists" and nobody sees it.
func (m *mapper) warnAutomationOnlyStarts() {
	for _, s := range m.doc.Slices {
		// an answer to a call out is guarded on purpose: a call has one outcome
		if s.Pattern != PatternAutomation || s.Effect != nil || s.ForEach != nil {
			continue
		}
		agg, ok := m.quietAggregate(s.CommandID)
		if !ok || m.namesOwnStream(s) || m.showsRefusedWhenThere(s, agg) {
			continue
		}
		name := m.commandName(s.CommandID)
		var others []string
		startsOnly := false
		for _, c := range m.byAggregate[agg].Commands {
			switch {
			case c.Name == name:
				startsOnly = c.Once && !c.CanBeginAgain
			case !c.RequiresExisting:
				others = append(others, c.Name)
			}
		}
		if startsOnly && len(others) > 0 {
			m.rep.warnf("automation %q sends %q, which only starts a %s, to the one its event names in %q; %s can start "+
				"it first, and then this is refused as already there and nothing shows it. If it can be there already, "+
				"add a scenario that begins with it: what it records, or that it is refused", s.ID, s.CommandID, agg, s.TargetIDField, strings.Join(others, ", "))
		}
	}
}

// quietAggregate is aggregateFor without its report: mapping already made it.
func (m *mapper) quietAggregate(commandID string) (string, bool) {
	for _, tagged := range []string{m.doc.Commands[commandID].Aggregate, m.opts.AggregateOverrides[commandID]} {
		if tagged != "" {
			agg := LowerFirst(scaffold.SanitizeName(tagged))
			_, ok := m.byAggregate[agg]
			return agg, ok
		}
	}
	return "", false
}

// showsRefusedWhenThere: the document says the refusal is meant.
func (m *mapper) showsRefusedWhenThere(s Slice, agg string) bool {
	return slices.ContainsFunc(s.Scenarios, func(sc Scenario) bool {
		return sc.Kind == KindError && m.scenarioNetExists(sc, agg)
	})
}

// namesOwnStream: the target id is the trigger's own id, so there is one
// target for each trigger's stream, and starting it is the ordinary case.
func (m *mapper) namesOwnStream(s Slice) bool {
	for _, evID := range s.TriggerEventIDs {
		if idField(m.doc.Events[evID].Fields) != s.TargetIDField {
			return false
		}
	}
	return true
}

func idField(fields []Field) string {
	for _, f := range fields {
		if f.IDAttribute {
			return f.Name
		}
	}
	return ""
}

// rollupEvents: the events a count, sum or groupBy reads. They name their row
// by a field of their own and are never merged into the row of their stream.
func rollupEvents(fields []Field) map[string]bool {
	out := map[string]bool{}
	var add func([]Field)
	add = func(fields []Field) {
		for _, f := range fields {
			if d := f.Derivation; d != nil {
				for _, id := range slices.Concat(d.IncrementOnEventIDs, d.DecrementOnEventIDs, d.AddOnEventIDs, d.SubtractOnEventIDs) {
					out[id] = true
				}
			}
			add(f.Subfields)
		}
	}
	add(fields)
	return out
}

// warnRefusedBeforeItsWords: a scenario shows a refusal for a request the
// gateway refuses before it is decided (CommandRequests), so a caller from
// outside reads the gateway's words and not the scenario's. Only for what
// comes from outside: what the program or another system sends is not checked.
// Who may send the command is asked first, so that refusal is as it shows.
func (m *mapper) warnRefusedBeforeItsWords() {
	missing, scenarios := map[string][]string{}, map[string][]string{}
	for _, s := range m.doc.Slices {
		if s.Pattern != PatternStateChange || s.ScreenID == "" && s.IngressID == "" {
			continue
		}
		whens := acceptedWhens(m.doc, s.CommandID)
		for _, sc := range s.Scenarios {
			when, err := sc.CommandRef()
			if sc.Kind != KindError || err != nil || when.CommandID != s.CommandID || len(when.Data) == 0 {
				continue
			}
			if then, err := sc.ErrorThen(); err != nil || m.refusesTheSender(s.CommandID, then.Error.Message) {
				continue
			}
			var says map[string]json.RawMessage
			if json.Unmarshal(when.Data, &says) != nil {
				continue
			}
			refused := false
			for _, f := range m.doc.Commands[s.CommandID].Fields {
				if v, there := says[f.Name]; there && string(v) != "null" || mayBeLeftOut(f, whens) {
					continue
				}
				refused = true
				if name := strconv.Quote(f.Name); !slices.Contains(missing[s.CommandID], name) {
					missing[s.CommandID] = append(missing[s.CommandID], name)
				}
			}
			if refused {
				scenarios[s.CommandID] = append(scenarios[s.CommandID], sc.ID)
			}
		}
	}
	for _, id := range sortedKeys(scenarios) {
		m.rep.warnf("command %q sent from outside without %s is refused before it is decided (400, \"the command is missing ...\"), so a "+
			"caller does not read the words shown in %s. If those words are for a request without it, mark the field optional; if not, "+
			"give the scenario the field", id, strings.Join(missing[id], ", "), strings.Join(scenarios[id], ", "))
	}
}

// refusesTheSender: message is what the gateway says to a caller who may not
// send the command, as verify expects it.
func (m *mapper) refusesTheSender(commandID, message string) bool {
	cmd := m.doc.Commands[commandID]
	if cmd.Scope != nil && cmd.Scope.Message != "" && message == cmd.Scope.Message {
		return true
	}
	return message == cmdauth.NotAuthorized(TypeName(cmd.Name, commandID), LowerFirst(scaffold.SanitizeName(cmd.Aggregate)))
}
