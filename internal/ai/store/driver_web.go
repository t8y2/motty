//go:build js

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// A page has no sqlite engine. This driver registers itself under the name the
// store already opens ("sqlite") and sends each statement to the relay, whose
// copy of this package runs the real database. The wire types live in
// web_wire.go; the relay's handler is cmd/motty-relay/ai_sql.go.
var (
	webMu        sync.Mutex
	webTransport func(SQLRequest) (SQLResult, error)
)

// SetWebTransport installs the relay behind the driver. A store opened without
// one fails every statement.
func SetWebTransport(transport func(SQLRequest) (SQLResult, error)) {
	webMu.Lock()
	defer webMu.Unlock()
	webTransport = transport
}

func callSQL(ctx context.Context, request SQLRequest) (SQLResult, error) {
	if err := ctx.Err(); err != nil {
		return SQLResult{}, err
	}
	webMu.Lock()
	transport := webTransport
	webMu.Unlock()
	if transport == nil {
		return SQLResult{}, errors.New("ai store: the page has no relay")
	}
	result, err := transport(request)
	if err != nil {
		return SQLResult{}, err
	}
	if result.Error != "" {
		return SQLResult{}, errors.New(result.Error)
	}
	return result, nil
}

func init() { sql.Register("sqlite", webDriver{}) }

type webDriver struct{}

func (webDriver) Open(string) (driver.Conn, error) { return &webConn{}, nil }

type webConn struct {
	tx     string
	closed bool
}

func (conn *webConn) Prepare(query string) (driver.Stmt, error) {
	return &webStmt{conn: conn, query: query}, nil
}

func (conn *webConn) Close() error {
	if conn.closed {
		return nil
	}
	conn.closed = true
	if conn.tx != "" {
		tx := conn.tx
		conn.tx = ""
		_, _ = callSQL(context.Background(), SQLRequest{Op: "rollback", Tx: tx})
	}
	return nil
}

func (conn *webConn) Begin() (driver.Tx, error) {
	return conn.begin(context.Background())
}

func (conn *webConn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	return conn.begin(ctx)
}

func (conn *webConn) begin(ctx context.Context) (driver.Tx, error) {
	result, err := callSQL(ctx, SQLRequest{Op: "begin"})
	if err != nil {
		return nil, err
	}
	conn.tx = result.Tx
	return &webTx{conn: conn, id: result.Tx}, nil
}

func (conn *webConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return conn.exec(ctx, query, namedArgs(args))
}

func (conn *webConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return conn.query(ctx, query, namedArgs(args))
}

func (conn *webConn) exec(ctx context.Context, query string, args []SQLValue) (driver.Result, error) {
	result, err := callSQL(ctx, SQLRequest{Op: "exec", Tx: conn.tx, SQL: query, Args: args})
	if err != nil {
		return nil, err
	}
	return webResult{lastID: result.LastInsertID, affected: result.RowsAffected}, nil
}

func (conn *webConn) query(ctx context.Context, query string, args []SQLValue) (driver.Rows, error) {
	result, err := callSQL(ctx, SQLRequest{Op: "query", Tx: conn.tx, SQL: query, Args: args})
	if err != nil {
		return nil, err
	}
	return &webRows{columns: result.Columns, rows: result.Rows}, nil
}

type webTx struct {
	conn *webConn
	id   string
}

func (tx *webTx) Commit() error {
	_, err := callSQL(context.Background(), SQLRequest{Op: "commit", Tx: tx.id})
	if tx.conn.tx == tx.id {
		tx.conn.tx = ""
	}
	return err
}

func (tx *webTx) Rollback() error {
	_, err := callSQL(context.Background(), SQLRequest{Op: "rollback", Tx: tx.id})
	if tx.conn.tx == tx.id {
		tx.conn.tx = ""
	}
	return err
}

type webStmt struct {
	conn  *webConn
	query string
}

func (*webStmt) Close() error  { return nil }
func (*webStmt) NumInput() int { return -1 }

func (stmt *webStmt) Exec(args []driver.Value) (driver.Result, error) {
	return stmt.conn.exec(context.Background(), stmt.query, valuesArgs(args))
}

func (stmt *webStmt) Query(args []driver.Value) (driver.Rows, error) {
	return stmt.conn.query(context.Background(), stmt.query, valuesArgs(args))
}

func (stmt *webStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return stmt.conn.exec(ctx, stmt.query, namedArgs(args))
}

func (stmt *webStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return stmt.conn.query(ctx, stmt.query, namedArgs(args))
}

type webResult struct {
	lastID   int64
	affected int64
}

func (result webResult) LastInsertId() (int64, error) { return result.lastID, nil }
func (result webResult) RowsAffected() (int64, error) { return result.affected, nil }

type webRows struct {
	columns []string
	rows    [][]SQLValue
	index   int
}

func (rows *webRows) Columns() []string { return rows.columns }
func (rows *webRows) Close() error      { return nil }

func (rows *webRows) Next(dest []driver.Value) error {
	if rows.index >= len(rows.rows) {
		return io.EOF
	}
	row := rows.rows[rows.index]
	rows.index++
	for index := range dest {
		if index < len(row) {
			dest[index] = row[index].driverValue()
		} else {
			dest[index] = nil
		}
	}
	return nil
}

// driverValue turns one cell back into what database/sql expects.
func (value SQLValue) driverValue() driver.Value {
	switch value.Kind {
	case "int":
		return value.Int
	case "float":
		return value.Float
	case "text":
		return value.Text
	case "blob":
		return value.Blob
	case "bool":
		return value.Bool
	default:
		return nil
	}
}

func namedArgs(args []driver.NamedValue) []SQLValue {
	out := make([]SQLValue, len(args))
	for index, arg := range args {
		out[index] = wireValue(arg.Value)
	}
	return out
}

func valuesArgs(args []driver.Value) []SQLValue {
	out := make([]SQLValue, len(args))
	for index, arg := range args {
		out[index] = wireValue(arg)
	}
	return out
}

func wireValue(value driver.Value) SQLValue {
	switch typed := value.(type) {
	case nil:
		return SQLValue{Kind: "null"}
	case int64:
		return SQLValue{Kind: "int", Int: typed}
	case float64:
		return SQLValue{Kind: "float", Float: typed}
	case bool:
		return SQLValue{Kind: "bool", Bool: typed}
	case []byte:
		return SQLValue{Kind: "blob", Blob: typed}
	case string:
		return SQLValue{Kind: "text", Text: typed}
	case time.Time:
		return SQLValue{Kind: "text", Text: typed.UTC().Format(time.RFC3339Nano)}
	default:
		return SQLValue{Kind: "text", Text: fmt.Sprint(typed)}
	}
}
