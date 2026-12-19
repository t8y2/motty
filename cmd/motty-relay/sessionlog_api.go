package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"motty/internal/sessionlog"
)

// The browser build has no SQLite driver, so the session-log page keeps its
// journal on the relay. These endpoints are the thin wire for that store: the
// same calls the desktop makes on its own file, over the relay's login or token.
const sessionLogBodyLimit = 1 << 20

func registerSessionLog(store *sessionlog.Store, token string) {
	command := func(call func(*json.Decoder) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !authorize(w, r, token) {
				return
			}
			if store == nil {
				http.Error(w, "session log unavailable", http.StatusServiceUnavailable)
				return
			}
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, sessionLogBodyLimit))
			if err := call(decoder); err != nil {
				sessionLogError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
	query := func(call func(*json.Decoder) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !authorize(w, r, token) {
				return
			}
			if store == nil {
				http.Error(w, "session log unavailable", http.StatusServiceUnavailable)
				return
			}
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, sessionLogBodyLimit))
			response, err := call(decoder)
			if err != nil {
				sessionLogError(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(response)
		}
	}

	http.HandleFunc("/sessionlog/start", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteStart
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.Start(request.Record)
	}))
	http.HandleFunc("/sessionlog/event", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteEvent
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.AppendEvent(request.Event)
	}))
	http.HandleFunc("/sessionlog/finish", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteFinish
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.Finish(request.ID, request.Status, request.EndedAt, request.Reason)
	}))
	http.HandleFunc("/sessionlog/recover", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteRecover
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.Recover(request.RunID, request.At)
	}))
	http.HandleFunc("/sessionlog/favorite", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteFavorite
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.SetFavorite(request.ID, request.On)
	}))
	http.HandleFunc("/sessionlog/delete", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteDelete
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.Delete(request.ID)
	}))
	http.HandleFunc("/sessionlog/clear", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteClear
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.Clear(request.IncludeFavorites)
	}))
	http.HandleFunc("/sessionlog/delete-selection", command(func(decoder *json.Decoder) error {
		var request sessionlog.RemoteDeleteSelection
		if err := decoder.Decode(&request); err != nil {
			return errBadSessionLog
		}
		return store.DeleteSelection(request.IDs, request.IncludeFavorites)
	}))
	http.HandleFunc("/sessionlog/list", query(func(decoder *json.Decoder) (any, error) {
		var request sessionlog.RemoteList
		if err := decoder.Decode(&request); err != nil {
			return nil, errBadSessionLog
		}
		return store.List(request.Query)
	}))
	http.HandleFunc("/sessionlog/events", query(func(decoder *json.Decoder) (any, error) {
		var request sessionlog.RemoteEventsRequest
		if err := decoder.Decode(&request); err != nil {
			return nil, errBadSessionLog
		}
		events, err := store.Events(request.ID)
		if err != nil {
			return nil, err
		}
		return sessionlog.RemoteEvents{Events: events}, nil
	}))
	http.HandleFunc("/sessionlog/stats", query(func(decoder *json.Decoder) (any, error) {
		var request struct{}
		if err := decoder.Decode(&request); err != nil {
			return nil, errBadSessionLog
		}
		return store.Stats()
	}))
	http.HandleFunc("/sessionlog/preview-clear", query(func(decoder *json.Decoder) (any, error) {
		var request sessionlog.RemoteClear
		if err := decoder.Decode(&request); err != nil {
			return nil, errBadSessionLog
		}
		return store.PreviewClear(request.IncludeFavorites)
	}))
}

// errBadSessionLog marks a malformed call; it maps to the store's invalid-record
// answer so the page shows the same refusal.
var errBadSessionLog = errors.New("session log: bad request")

func sessionLogError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errBadSessionLog), errors.Is(err, sessionlog.ErrInvalidRecord):
		http.Error(w, "bad session log request", http.StatusBadRequest)
	case errors.Is(err, sessionlog.ErrNotFound):
		http.Error(w, "session record not found", http.StatusNotFound)
	case errors.Is(err, sessionlog.ErrClosed):
		http.Error(w, "session log unavailable", http.StatusServiceUnavailable)
	default:
		log.Printf("session log: %v", err)
		http.Error(w, "session log failed", http.StatusInternalServerError)
	}
}
