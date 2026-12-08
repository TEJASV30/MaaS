package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
)

// Fields that must be set before an entry can be APPROVED (PRD A1.4: the simulator and llm-d need them).
var publishFields = map[string][]string{
	"models": {"name", "vram_required_gb"},
	"gpus":   {"name", "vram_per_gpu_gb", "hourly_cost_usd"},
}

func catalogKind(r *http.Request) (string, error) {
	k := r.PathValue("kind")
	if _, ok := publishFields[k]; !ok {
		return "", httpErr{404, "unknown catalog " + k}
	}
	return k, nil
}

func missing(data map[string]any, keys []string) (out []string) {
	for _, k := range keys {
		if v, ok := data[k]; !ok || v == nil || v == "" {
			out = append(out, k)
		}
	}
	return out
}

func (a *app) listCatalog(w http.ResponseWriter, r *http.Request, u who) error {
	kind, err := catalogKind(r)
	if err != nil {
		return err
	}
	return a.queryJSON(w, `SELECT json_group_array(json_object('id', id, 'status', status, 'data', json(data)) ORDER BY id)
		FROM catalog WHERE kind = ? AND (NOT ? OR status = 'APPROVED')`, kind, u.role == client)
}

func (a *app) createCatalog(w http.ResponseWriter, r *http.Request, u who) error {
	kind, err := catalogKind(r)
	if err != nil {
		return err
	}
	var data map[string]any
	if err := decode(r, &data); err != nil {
		return err
	}
	if m := missing(data, []string{"name"}); m != nil {
		return bad("missing fields: %v", m)
	}
	var id int64
	err = a.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO catalog(kind, data) VALUES (?, ?)", kind, mustJSON(data))
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return audit(tx, u, kind, id, "create", data)
	})
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, map[string]any{"id": id, "status": "DRAFT"})
}

func (a *app) updateCatalog(w http.ResponseWriter, r *http.Request, u who) error {
	kind, err := catalogKind(r)
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var data map[string]any
	if err := decode(r, &data); err != nil {
		return err
	}
	err = a.tx(func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRow("SELECT status FROM catalog WHERE id = ? AND kind = ?", id, kind).Scan(&status); err != nil {
			return err
		}
		required := []string{"name"}
		if status == "APPROVED" {
			required = publishFields[kind]
		}
		if m := missing(data, required); m != nil {
			return bad("missing fields: %v", m)
		}
		if _, err := tx.Exec("UPDATE catalog SET data = ? WHERE id = ?", mustJSON(data), id); err != nil {
			return err
		}
		return audit(tx, u, kind, id, "edit", data)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) setCatalogStatus(w http.ResponseWriter, r *http.Request, u who) error {
	kind, err := catalogKind(r)
	if err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var b struct {
		Status string `json:"status"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if !slices.Contains([]string{"DRAFT", "APPROVED", "DEPRECATED"}, b.Status) {
		return bad("status must be DRAFT, APPROVED or DEPRECATED")
	}
	err = a.tx(func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRow("SELECT data FROM catalog WHERE id = ? AND kind = ?", id, kind).Scan(&raw); err != nil {
			return err
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return err
		}
		if m := missing(data, publishFields[kind]); b.Status == "APPROVED" && m != nil {
			return bad("cannot publish, missing fields: %v", m)
		}
		if _, err := tx.Exec("UPDATE catalog SET status = ? WHERE id = ?", b.Status, id); err != nil {
			return err
		}
		return audit(tx, u, kind, id, "status", b)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) grantFPN(w http.ResponseWriter, r *http.Request, u who) error {
	c, fpn := r.PathValue("client"), r.PathValue("fpn")
	err := a.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR IGNORE INTO client_fpns(client_id, fpn) VALUES (?, ?)", c, fpn); err != nil {
			return err
		}
		return audit(tx, u, "client_fpn", 0, "grant", map[string]string{"client_id": c, "fpn": fpn})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
