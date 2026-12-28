package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"motty/internal/configstore"
)

// stateServer publishes the relay's configuration store to browser pages. The
// relay's SQLite database is the authority: pages load a read-through cache
// from it and send every change, merge and clock update here before their
// stores report success.
type stateServer struct {
	store          *configstore.Store
	token          string
	onChange       func()
	onGrantsChange func()
}

func registerState(mux *http.ServeMux, store *configstore.Store, token string) *stateServer {
	service := &stateServer{store: store, token: token}
	mux.HandleFunc("/state", service.serveState)
	mux.HandleFunc("/state/commit", service.serveCommit)
	mux.HandleFunc("/state/restore", service.serveRestore)
	mux.HandleFunc("/state/merge", service.serveMerge)
	mux.HandleFunc("/state/observe", service.serveObserve)
	mux.HandleFunc("/state/prune", service.servePrune)
	mux.HandleFunc("/state/stamp", service.serveStamp)
	return service
}

// stateDocument is the body of GET /state.
type stateDocument struct {
	Grants  configstore.WebGrants `json:"grants"`
	Records []configstore.Record  `json:"records"`
}

// stateCommitDocument is the answer of POST /state/commit.
type stateCommitDocument struct {
	Written int                  `json:"written"`
	Records []configstore.Record `json:"records"`
}

// stateMergeDocument is the request body of POST /state/merge.
type stateMergeDocument struct {
	Records []configstore.Record `json:"records"`
}

// stateMergeDocumentReply is the answer of POST /state/merge.
type stateMergeDocumentReply struct {
	Applied []configstore.Record `json:"applied,omitempty"`
	Refused int                  `json:"refused,omitempty"`
	Records []configstore.Record `json:"records"`
}

// stateObserveDocument is the request body of POST /state/observe.
type stateObserveDocument struct {
	Stamps []configstore.Stamp `json:"stamps"`
}

// statePruneDocument is the request body of POST /state/prune.
type statePruneDocument struct {
	KeepMillis int64 `json:"keep_millis"`
}

// statePruneReply is the answer of POST /state/prune.
type statePruneReply struct {
	Pruned int `json:"pruned"`
}

// stateStampReply is the answer of POST /state/stamp.
type stateStampReply struct {
	Stamp configstore.Stamp `json:"stamp"`
}

func (service *stateServer) serveState(w http.ResponseWriter, r *http.Request) {
	if !authorize(w, r, service.token) {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	records, err := service.store.Records()
	if err != nil {
		log.Printf("state: read: %v", err)
		http.Error(w, "cannot read state", http.StatusInternalServerError)
		return
	}
	grants, err := service.store.WebGrants(r.Context())
	if err != nil {
		http.Error(w, "cannot read MCP grants", http.StatusInternalServerError)
		return
	}
	writeStateJSON(w, stateDocument{Records: records, Grants: grants})
}

// serveCommit applies one change from the browser workbench to the relay's
// SQLite database and answers with the records after the commit. The browser
// keeps only a read-through cache; every edit is durable here before the page
// is told it succeeded.
func (service *stateServer) serveCommit(w http.ResponseWriter, r *http.Request) {
	service.serveChange(w, r, false)
}

func (service *stateServer) serveRestore(w http.ResponseWriter, r *http.Request) {
	service.serveChange(w, r, true)
}

func (service *stateServer) serveChange(w http.ResponseWriter, r *http.Request, restore bool) {
	if !authorize(w, r, service.token) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16<<20)
	var document configstore.ChangeDocument
	if err := json.NewDecoder(body).Decode(&document); err != nil {
		http.Error(w, "bad state change", http.StatusBadRequest)
		return
	}
	apply := service.store.Commit
	if restore {
		// Even a restore of only secrets has to save the recovery copy.
		apply = service.store.Restore
	} else if err := document.ValidateBasic(); err != nil {
		http.Error(w, "bad state change", http.StatusBadRequest)
		return
	}
	written, err := apply(document.Change())
	if err != nil {
		log.Printf("state: commit: %v", err)
		writeStateError(w, err, "conflict", "cannot commit state")
		return
	}
	records, err := service.store.Records()
	if err != nil {
		log.Printf("state: read after commit: %v", err)
		http.Error(w, "cannot read state", http.StatusInternalServerError)
		return
	}
	if document.Grants != nil && service.onGrantsChange != nil {
		service.onGrantsChange()
	}
	if written > 0 && service.onChange != nil {
		service.onChange()
	}
	writeStateJSON(w, stateCommitDocument{Written: written, Records: records})
}

// serveMerge takes records a browser received from another device (a cloud
// sync round) and keeps the later version of each in the relay's database. The
// page's cache is only a copy; without this the merged records would live in
// one browser tab and vanish with it.
func (service *stateServer) serveMerge(w http.ResponseWriter, r *http.Request) {
	if !authorize(w, r, service.token) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16<<20)
	var document stateMergeDocument
	if err := json.NewDecoder(body).Decode(&document); err != nil {
		http.Error(w, "bad state merge", http.StatusBadRequest)
		return
	}
	result, err := service.store.Merge(document.Records)
	if err != nil {
		log.Printf("state: merge: %v", err)
		writeStateError(w, err, "", "cannot merge state")
		return
	}
	records, err := service.store.Records()
	if err != nil {
		log.Printf("state: read after merge: %v", err)
		http.Error(w, "cannot read state", http.StatusInternalServerError)
		return
	}
	if len(result.Applied) > 0 && service.onChange != nil {
		service.onChange()
	}
	writeStateJSON(w, stateMergeDocumentReply{Applied: result.Applied, Refused: result.Refused, Records: records})
}

// serveObserve moves the relay's clock past stamps a browser received from
// another device, so an edit made through the relay afterwards is later than
// what was received and wins the next merge.
func (service *stateServer) serveObserve(w http.ResponseWriter, r *http.Request) {
	if !authorize(w, r, service.token) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := http.MaxBytesReader(w, r.Body, 1<<20)
	var document stateObserveDocument
	if err := json.NewDecoder(body).Decode(&document); err != nil {
		http.Error(w, "bad state stamps", http.StatusBadRequest)
		return
	}
	if err := service.store.Observe(document.Stamps...); err != nil {
		log.Printf("state: observe: %v", err)
		writeStateError(w, err, "", "cannot observe state stamps")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// servePrune forgets tombstones older than the requested age in the relay's
// database, as a device does after every sync round.
func (service *stateServer) servePrune(w http.ResponseWriter, r *http.Request) {
	if !authorize(w, r, service.token) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := http.MaxBytesReader(w, r.Body, 1<<20)
	var document statePruneDocument
	if err := json.NewDecoder(body).Decode(&document); err != nil || document.KeepMillis <= 0 {
		http.Error(w, "bad state prune", http.StatusBadRequest)
		return
	}
	keep := time.Duration(document.KeepMillis) * time.Millisecond
	pruned, err := service.store.Prune(keep)
	if err != nil {
		log.Printf("state: prune: %v", err)
		writeStateError(w, err, "", "cannot prune state")
		return
	}
	writeStateJSON(w, statePruneReply{Pruned: pruned})
}

// serveStamp issues the next stamp from the relay's clock. The browser uses it
// for versions kept outside the records (the saved passwords), which are
// compared with records by the same clock.
func (service *stateServer) serveStamp(w http.ResponseWriter, r *http.Request) {
	if !authorize(w, r, service.token) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	stamp, err := service.store.NextStamp()
	if err != nil {
		log.Printf("state: stamp: %v", err)
		writeStateError(w, err, "", "cannot issue a state stamp")
		return
	}
	writeStateJSON(w, stateStampReply{Stamp: stamp})
}

// writeStateError answers a failed store operation, keeping a busy database
// distinct from a conflict or an internal failure.
func writeStateError(w http.ResponseWriter, err error, conflict, message string) {
	switch {
	case conflict != "" && errors.Is(err, configstore.ErrConflict):
		http.Error(w, conflict, http.StatusConflict)
	case errors.Is(err, configstore.ErrBusy):
		http.Error(w, "busy", http.StatusServiceUnavailable)
	default:
		http.Error(w, message, http.StatusInternalServerError)
	}
}

func writeStateJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
