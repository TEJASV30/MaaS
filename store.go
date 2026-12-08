package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS catalog (
	id     INTEGER PRIMARY KEY,
	kind   TEXT NOT NULL,                 -- models | gpus
	status TEXT NOT NULL DEFAULT 'DRAFT', -- DRAFT | APPROVED | DEPRECATED
	data   TEXT NOT NULL                  -- JSON; schema still open (PRD open question)
);
CREATE TABLE IF NOT EXISTS client_fpns (
	client_id TEXT NOT NULL,
	fpn       TEXT NOT NULL,
	PRIMARY KEY (client_id, fpn)
);
CREATE TABLE IF NOT EXISTS requests (
	id         INTEGER PRIMARY KEY,
	client_id  TEXT NOT NULL,
	status     TEXT NOT NULL,
	pre_delete TEXT NOT NULL DEFAULT '',
	data       TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS audit (
	id        INTEGER PRIMARY KEY,
	at        TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	actor     TEXT NOT NULL,
	role      TEXT NOT NULL,
	entity    TEXT NOT NULL,
	entity_id INTEGER NOT NULL,
	action    TEXT NOT NULL,
	detail    TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS audit_no_update BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT, 'audit is append-only'); END;
CREATE TRIGGER IF NOT EXISTS audit_no_delete BEFORE DELETE ON audit BEGIN SELECT RAISE(ABORT, 'audit is append-only'); END;
`

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // shortcut: one connection serialises all writes; move to Postgres when traffic needs concurrency
	_, err = db.Exec(schema)
	return db, err
}

func (a *app) tx(f func(*sql.Tx) error) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func audit(tx *sql.Tx, u who, entity string, id int64, action string, detail any) error {
	_, err := tx.Exec("INSERT INTO audit(actor, role, entity, entity_id, action, detail) VALUES (?, ?, ?, ?, ?, ?)",
		u.user, u.role, entity, id, action, mustJSON(detail))
	return err
}

func exists(tx *sql.Tx, q string, args ...any) (bool, error) {
	var ok bool
	err := tx.QueryRow("SELECT EXISTS("+q+")", args...).Scan(&ok)
	return ok, err
}

// queryJSON writes the single JSON value the query builds in SQLite (needs SQLite >= 3.44 for ORDER BY in aggregates).
func (a *app) queryJSON(w http.ResponseWriter, q string, args ...any) error {
	var s string
	if err := a.db.QueryRow(q, args...).Scan(&s); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_, err := io.WriteString(w, s)
	return err
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only called with values decoded from JSON or plain structs
	}
	return string(b)
}

func (a *app) listAudit(w http.ResponseWriter, r *http.Request, u who) error {
	// shortcut: newest 500 only, no paging; add a cursor when the UI needs history.
	return a.queryJSON(w, `SELECT json_group_array(json_object('id', id, 'at', at, 'actor', actor, 'role', role,
		'entity', entity, 'entity_id', entity_id, 'action', action, 'detail', json(detail)) ORDER BY id DESC)
		FROM (SELECT * FROM audit ORDER BY id DESC LIMIT 500)`)
}
