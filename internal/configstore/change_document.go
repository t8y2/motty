package configstore

import "errors"

// ExpectedRecord is one record version a Change requires to still be current.
type ExpectedRecord struct {
	Key
	Payload []byte `json:"payload,omitempty"`
}

// ChangeDocument is the JSON form of the shared-record part of a Change, sent
// between the browser workbench and the relay that owns the database.
// Device-local values (Local, LocalPatch, ExpectedLocal, MergeLocal) stay on
// the page: they belong to the browser profile, not to the relay.
type ChangeDocument struct {
	Grants        *WebGrantsChange   `json:"grants,omitempty"`
	Writer        string             `json:"writer,omitempty"`
	Restamp       bool               `json:"restamp,omitempty"`
	Put           []Entry            `json:"put,omitempty"`
	Delete        []Key              `json:"delete,omitempty"`
	Patch         []PatchEntry       `json:"patch,omitempty"`
	Expected      []ExpectedRecord   `json:"expected,omitempty"`
	ExpectedKinds map[string][]Entry `json:"expectedKinds,omitempty"`
}

// RecordsOnly extracts the shared-record part of change. The boolean reports
// whether anything in it touches a record; a local-only edit never reaches the
// relay.
func RecordsOnly(change Change) (ChangeDocument, bool) {
	document := ChangeDocument{
		Writer:        change.Writer,
		Restamp:       change.Restamp,
		Put:           change.Put,
		Delete:        change.Delete,
		Patch:         change.Patch,
		ExpectedKinds: change.ExpectedKinds,
	}
	for key, payload := range change.Expected {
		document.Expected = append(document.Expected, ExpectedRecord{Key: key, Payload: payload})
	}
	touched := len(document.Put) > 0 || len(document.Delete) > 0 || len(document.Patch) > 0 ||
		len(document.Expected) > 0 || len(document.ExpectedKinds) > 0
	return document, touched
}

// Change turns the document into a Change for Store.Commit.
func (document ChangeDocument) Change() Change {
	change := Change{
		Writer:        document.Writer,
		Restamp:       document.Restamp,
		Put:           document.Put,
		Delete:        document.Delete,
		Patch:         document.Patch,
		ExpectedKinds: document.ExpectedKinds,
	}
	for _, expected := range document.Expected {
		if change.Expected == nil {
			change.Expected = map[Key][]byte{}
		}
		change.Expected[expected.Key] = expected.Payload
	}
	if g := document.Grants; g != nil {
		change.Local = map[string][]byte{WebGrantsKey: g.After.encoded()}
		change.ExpectedLocal = map[string][]byte{WebGrantsKey: g.Before.encoded()}
	}
	return change
}

// ErrNoRecords reports a document that carries no shared-record change.
var ErrNoRecords = errors.New("config store: change carries no records")

// ValidateBasic rejects a document with an empty required field before it is
// sent to a store.
func (document ChangeDocument) ValidateBasic() error {
	if document.Grants == nil && len(document.Put) == 0 && len(document.Delete) == 0 && len(document.Patch) == 0 &&
		len(document.Expected) == 0 && len(document.ExpectedKinds) == 0 {
		return ErrNoRecords
	}
	return nil
}
