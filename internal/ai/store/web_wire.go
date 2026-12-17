package store

// SQLRequest is one statement the browser build's store sends to the relay
// that keeps its database. The driver and the relay share these types.
type SQLRequest struct {
	// Op is what to do: "exec" and "query" run SQL, and "begin", "commit" and
	// "rollback" manage a transaction.
	Op  string `json:"op"`
	Tx  string `json:"tx,omitempty"`
	SQL string `json:"sql,omitempty"`
	// Args are the statement's parameters, in order.
	Args []SQLValue `json:"args,omitempty"`
}

// SQLValue is one argument or result cell, tagged with its type so integers and
// blobs stay what they are through JSON.
type SQLValue struct {
	Kind  string  `json:"kind"` // "null", "int", "float", "text", "blob" or "bool"
	Int   int64   `json:"int,omitempty"`
	Float float64 `json:"float,omitempty"`
	Text  string  `json:"text,omitempty"`
	Blob  []byte  `json:"blob,omitempty"`
	Bool  bool    `json:"bool,omitempty"`
}

// SQLResult is what one request returned.
type SQLResult struct {
	Tx           string       `json:"tx,omitempty"`
	Columns      []string     `json:"columns,omitempty"`
	Rows         [][]SQLValue `json:"rows,omitempty"`
	LastInsertID int64        `json:"lastInsertId,omitempty"`
	RowsAffected int64        `json:"rowsAffected,omitempty"`
	Error        string       `json:"error,omitempty"`
}
