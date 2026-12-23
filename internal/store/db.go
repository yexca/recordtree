// Package store reads and writes the SQLite database that holds the library.
//
// Queries are methods of Reader, which DB and Tx embed. Every change is a method of Tx and runs
// inside DB.Write, so it is part of one write transaction.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// readConnections bounds the queries that run at the same time.
const readConnections = 4

// DB is an open library database. It is safe for concurrent use.
type DB struct {
	Reader
	path   string
	writer *sql.DB // One connection: SQLite allows one writer at a time.
	reader *sql.DB
}

// Open opens the database at path and creates the file when it is missing, but not its directory.
// It neither checks nor creates the schema: call RequireSupportedSchema or InitializeSchema next.
func Open(ctx context.Context, path string) (*DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	writer, err := openPool(path, 1, "_txlock", "immediate", "_journal_mode", "WAL")
	if err != nil {
		return nil, err
	}
	// The writer connects first, so the file exists in WAL mode before a query opens it.
	if err := writer.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("open database %s: %w", path, err), writer.Close())
	}
	reader, err := openPool(path, readConnections, "_query_only", "1")
	if err != nil {
		return nil, errors.Join(err, writer.Close())
	}
	return &DB{Reader: Reader{reader}, path: path, writer: writer, reader: reader}, nil
}

// openPool opens connections that all apply the same settings, because SQLite keeps PRAGMAs per
// connection. The options are pairs of a connection string key and its value.
func openPool(path string, connections int, options ...string) (*sql.DB, error) {
	query := url.Values{
		"_foreign_keys": {"1"},
		"_synchronous":  {"NORMAL"},
		"_busy_timeout": {"5000"},
	}
	for i := 0; i < len(options); i += 2 {
		query.Set(options[i], options[i+1])
	}
	pool, err := sql.Open("sqlite", fileURI(path, query))
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	pool.SetMaxOpenConns(connections)
	pool.SetMaxIdleConns(connections)
	return pool, nil
}

// fileURI returns the URI that SQLite opens a file by. path is absolute.
func fileURI(path string, query url.Values) string {
	file := filepath.ToSlash(path)
	if !strings.HasPrefix(file, "/") {
		file = "/" + file // SQLite reads file:///C:/name as C:/name.
	}
	uri := url.URL{Scheme: "file", Path: file, RawQuery: query.Encode()}
	return uri.String()
}

// Path returns the absolute path of the database file.
func (db *DB) Path() string { return db.path }

// Close closes every connection. Closing the last one merges the write-ahead log into the file.
func (db *DB) Close() error {
	return errors.Join(db.reader.Close(), db.writer.Close())
}

// Write runs change in one write transaction. It commits when change returns nil, and otherwise
// rolls back and returns the error. A Write that starts while another one runs, in this process or
// in another one, waits for it until ctx ends. So change must not call Write itself, and should not
// wait for anything slow. An error after the end of ctx matches ctx.Err().
func (db *DB) Write(ctx context.Context, change func(tx *Tx) error) error {
	transaction, err := db.begin(ctx)
	if err != nil {
		return withContextError(ctx, fmt.Errorf("begin transaction: %w", err))
	}
	defer transaction.Rollback() // Does nothing after a commit.
	statements := &statementCache{transaction: transaction, prepared: map[string]*sql.Stmt{}}
	if err := change(&Tx{Reader: Reader{statements}, statements: statements}); err != nil {
		return withContextError(ctx, err)
	}
	if err := transaction.Commit(); err != nil {
		return withContextError(ctx, fmt.Errorf("commit transaction: %w", err))
	}
	return nil
}

// withContextError adds the error of ctx to err when ctx has ended. database/sql then rolls back in
// the background, and what the transaction does next fails with an error that does not say why, such
// as "sql: statement is closed".
func withContextError(ctx context.Context, err error) error {
	if ended := ctx.Err(); ended != nil && !errors.Is(err, ended) {
		return fmt.Errorf("%w: %w", ended, err)
	}
	return err
}

// begin starts a write transaction. An import in another process can write for longer than SQLite's
// busy timeout. Nothing has run when that expires, so starting again is safe.
func (db *DB) begin(ctx context.Context) (*sql.Tx, error) {
	for {
		transaction, err := db.writer.BeginTx(ctx, nil)
		if sqliteErr, ok := errors.AsType[*sqlite.Error](err); !ok || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY {
			return transaction, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond): // Some conflicts are reported without waiting.
		}
	}
}

// Tx changes the database inside DB.Write. Its queries see its own changes. It must not be used
// after the function it was passed to returns.
type Tx struct {
	Reader
	statements *statementCache
}

// exec runs one statement and returns its result.
func (tx *Tx) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	statement, err := tx.statements.prepare(ctx, query)
	if err != nil {
		return nil, err
	}
	result, err := statement.ExecContext(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("write database: %w", err)
	}
	return result, nil
}

// insert runs one INSERT and returns the id of the new row.
func (tx *Tx) insert(ctx context.Context, query string, args ...any) (int64, error) {
	result, err := tx.exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// execEach runs one statement for every id. arguments returns the arguments for an id.
func (tx *Tx) execEach(ctx context.Context, query string, ids []int64, arguments func(id int64) []any) error {
	for _, id := range ids {
		if _, err := tx.exec(ctx, query, arguments(id)...); err != nil {
			return err
		}
	}
	return nil
}

// statementCache prepares each statement of a transaction once. An import runs a few statements
// hundreds of thousands of times.
type statementCache struct {
	transaction *sql.Tx
	prepared    map[string]*sql.Stmt // Closed with the transaction.
}

func (c *statementCache) prepare(ctx context.Context, query string) (*sql.Stmt, error) {
	if statement, ok := c.prepared[query]; ok {
		return statement, nil
	}
	statement, err := c.transaction.PrepareContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("prepare statement: %w", err)
	}
	c.prepared[query] = statement
	return statement, nil
}

func (c *statementCache) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	statement, err := c.prepare(ctx, query)
	if err != nil {
		return nil, err
	}
	return statement.QueryContext(ctx, args...)
}

// Reader queries the database. Each method sees the last committed state, or, inside DB.Write,
// the state of the transaction.
type Reader struct {
	source interface {
		QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	}
}

// selectAll returns every row of a query. scan returns the destinations for the columns of a row.
func selectAll[T any](ctx context.Context, r Reader, scan func(row *T) []any, query string, args ...any) ([]T, error) {
	rows, err := r.source.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query database: %w", err)
	}
	defer rows.Close()
	var result []T
	for rows.Next() {
		var row T
		if err := rows.Scan(scan(&row)...); err != nil {
			return nil, fmt.Errorf("read query result: %w", err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query database: %w", err)
	}
	return result, nil
}

// selectOne returns the first row of a query, or nil when there is none.
func selectOne[T any](ctx context.Context, r Reader, scan func(row *T) []any, query string, args ...any) (*T, error) {
	rows, err := selectAll(ctx, r, scan, query, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// column scans rows of a single column.
func column[T any](value *T) []any { return []any{value} }

// selectCount returns the number that a COUNT query selects.
func (r Reader) selectCount(ctx context.Context, query string, args ...any) (int64, error) {
	count, err := selectOne(ctx, r, column[int64], query, args...)
	if err != nil {
		return 0, err
	}
	return *count, nil
}

// sqlNow is the current time in the form that every time column stores.
const sqlNow = `strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`
