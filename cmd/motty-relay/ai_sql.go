package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"motty/internal/ai/store"
)

// aiSQLService answers the browser build's statements with this relay's copy of
// the assistant's database. The page runs the real store package; only its
// sqlite engine lives here (see internal/ai/store/driver_web.go).
type aiSQLService struct {
	db *sql.DB

	mu   sync.Mutex
	next int
	txs  map[string]*aiTx
}

// aiTx is one transaction the browser's store has open. It is not tied to the
// request that began it: the statements that use it arrive in later requests.
type aiTx struct {
	tx *sql.Tx
	at time.Time
}

// aiTxIdle is how long an abandoned transaction (a page that closed in the
// middle of a save) may hold the store's only connection.
const aiTxIdle = time.Minute

func newAISQLService(db *sql.DB) *aiSQLService {
	return &aiSQLService{db: db, txs: map[string]*aiTx{}}
}

// serveOne handles POST /ai/sql. Every failure is reported in the reply, so
// the driver can turn it into the statement's error.
func (service *aiSQLService) serveOne(w http.ResponseWriter, r *http.Request, token string) {
	if !authorize(w, r, token) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16<<20)
	var request store.SQLRequest
	if err := json.NewDecoder(body).Decode(&request); err != nil {
		http.Error(w, "bad statement", http.StatusBadRequest)
		return
	}
	result, err := service.run(r.Context(), request)
	if err != nil {
		log.Printf("ai sql: %s %q: %v", request.Op, request.SQL, err)
		result = store.SQLResult{Error: err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (service *aiSQLService) run(ctx context.Context, request store.SQLRequest) (store.SQLResult, error) {
	switch request.Op {
	case "begin":
		id, err := service.begin(ctx)
		return store.SQLResult{Tx: id}, err
	case "commit":
		tx := service.take(request.Tx)
		if tx == nil {
			return store.SQLResult{}, fmt.Errorf("ai sql: no transaction %q", request.Tx)
		}
		return store.SQLResult{}, tx.Commit()
	case "rollback":
		tx := service.take(request.Tx)
		if tx == nil {
			return store.SQLResult{}, fmt.Errorf("ai sql: no transaction %q", request.Tx)
		}
		return store.SQLResult{}, tx.Rollback()
	case "exec":
		args := statementArgs(request.Args)
		var result sql.Result
		var err error
		if tx := service.lookup(request.Tx); tx != nil {
			result, err = tx.ExecContext(ctx, request.SQL, args...)
		} else {
			result, err = service.db.ExecContext(ctx, request.SQL, args...)
		}
		if err != nil {
			return store.SQLResult{}, err
		}
		reply := store.SQLResult{}
		if id, idErr := result.LastInsertId(); idErr == nil {
			reply.LastInsertID = id
		}
		if affected, affectedErr := result.RowsAffected(); affectedErr == nil {
			reply.RowsAffected = affected
		}
		return reply, nil
	case "query":
		args := statementArgs(request.Args)
		var rows *sql.Rows
		var err error
		if tx := service.lookup(request.Tx); tx != nil {
			rows, err = tx.QueryContext(ctx, request.SQL, args...)
		} else {
			rows, err = service.db.QueryContext(ctx, request.SQL, args...)
		}
		if err != nil {
			return store.SQLResult{}, err
		}
		defer rows.Close()
		return readRows(rows)
	default:
		return store.SQLResult{}, fmt.Errorf("ai sql: unknown operation %q", request.Op)
	}
}

// begin starts a transaction that later requests will use. It is deliberately
// not tied to this request's context: that context ends when this reply is
// written, and database/sql would roll the transaction back with it.
func (service *aiSQLService) begin(context.Context) (string, error) {
	service.prune()
	tx, err := service.db.BeginTx(context.Background(), nil)
	if err != nil {
		return "", err
	}
	service.mu.Lock()
	service.next++
	id := fmt.Sprint(service.next)
	service.txs[id] = &aiTx{tx: tx, at: time.Now()}
	service.mu.Unlock()
	return id, nil
}

// prune rolls back transactions a page abandoned mid-save, so they do not hold
// the store's only connection forever.
func (service *aiSQLService) prune() {
	now := time.Now()
	service.mu.Lock()
	var expired []*sql.Tx
	for id, entry := range service.txs {
		if now.Sub(entry.at) > aiTxIdle {
			expired = append(expired, entry.tx)
			delete(service.txs, id)
		}
	}
	service.mu.Unlock()
	for _, tx := range expired {
		_ = tx.Rollback()
	}
}

func (service *aiSQLService) lookup(id string) *sql.Tx {
	if id == "" {
		return nil
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if entry := service.txs[id]; entry != nil {
		return entry.tx
	}
	return nil
}

func (service *aiSQLService) take(id string) *sql.Tx {
	service.mu.Lock()
	defer service.mu.Unlock()
	entry := service.txs[id]
	delete(service.txs, id)
	if entry == nil {
		return nil
	}
	return entry.tx
}

// statementArgs turns the wire values back into what database/sql accepts.
func statementArgs(values []store.SQLValue) []any {
	args := make([]any, len(values))
	for index, value := range values {
		switch value.Kind {
		case "int":
			args[index] = value.Int
		case "float":
			args[index] = value.Float
		case "text":
			args[index] = value.Text
		case "blob":
			args[index] = value.Blob
		case "bool":
			args[index] = value.Bool
		default:
			args[index] = nil
		}
	}
	return args
}

// readRows reads every row the statement returned, with each cell's type kept.
func readRows(rows *sql.Rows) (store.SQLResult, error) {
	columns, err := rows.Columns()
	if err != nil {
		return store.SQLResult{}, err
	}
	result := store.SQLResult{Columns: columns}
	for rows.Next() {
		values := make([]any, len(columns))
		destinations := make([]any, len(columns))
		for index := range values {
			destinations[index] = &values[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return store.SQLResult{}, err
		}
		row := make([]store.SQLValue, len(values))
		for index, value := range values {
			row[index] = cellValue(value)
		}
		result.Rows = append(result.Rows, row)
	}
	return result, rows.Err()
}

func cellValue(value any) store.SQLValue {
	switch typed := value.(type) {
	case nil:
		return store.SQLValue{Kind: "null"}
	case int64:
		return store.SQLValue{Kind: "int", Int: typed}
	case float64:
		return store.SQLValue{Kind: "float", Float: typed}
	case bool:
		return store.SQLValue{Kind: "bool", Bool: typed}
	case []byte:
		return store.SQLValue{Kind: "blob", Blob: typed}
	case string:
		return store.SQLValue{Kind: "text", Text: typed}
	case time.Time:
		return store.SQLValue{Kind: "text", Text: typed.UTC().Format(time.RFC3339Nano)}
	default:
		return store.SQLValue{Kind: "text", Text: fmt.Sprint(typed)}
	}
}
