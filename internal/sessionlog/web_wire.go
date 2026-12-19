package sessionlog

import "time"

// The browser build has no SQLite driver, so its store sends these calls to the
// relay that runs the real one. Both sides share the payload types, so the
// contract cannot drift.

type RemoteStart struct {
	Record Record `json:"record"`
}

type RemoteEvent struct {
	Event Event `json:"event"`
}

type RemoteFinish struct {
	ID      string    `json:"id"`
	Status  Status    `json:"status"`
	EndedAt time.Time `json:"endedAt"`
	Reason  Reason    `json:"reason"`
}

type RemoteRecover struct {
	RunID string    `json:"runId"`
	At    time.Time `json:"at"`
}

type RemoteList struct {
	Query Query `json:"query"`
}

type RemoteEvents struct {
	Events []Event `json:"events"`
}

type RemoteEventsRequest struct {
	ID string `json:"id"`
}

type RemoteFavorite struct {
	ID string `json:"id"`
	On bool   `json:"on"`
}

type RemoteDelete struct {
	ID string `json:"id"`
}

type RemoteClear struct {
	IncludeFavorites bool `json:"includeFavorites"`
}

type RemoteDeleteSelection struct {
	IDs              []string `json:"ids"`
	IncludeFavorites bool     `json:"includeFavorites"`
}
