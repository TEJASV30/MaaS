package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
)

// PRD U2.1.
type requestForm struct {
	ModelID       int64          `json:"model_id"`
	GPUID         int64          `json:"gpu_id"`
	Cloud         string         `json:"cloud"`
	GPUCount      int            `json:"gpu_count"`
	Replicas      int            `json:"replicas"`
	FPN           string         `json:"fpn"`
	Env           string         `json:"env"`
	Overrides     map[string]any `json:"overrides,omitempty"`
	Justification string         `json:"justification"`
	Simulator     map[string]any `json:"simulator"`
}

func (f requestForm) validate() error {
	switch {
	case f.Cloud != "aws" && f.Cloud != "gcp":
		return bad("cloud must be aws or gcp")
	case !slices.Contains([]string{"dev", "uat", "prod"}, f.Env):
		return bad("env must be dev, uat or prod")
	case f.GPUCount < 1 || f.Replicas < 1:
		return bad("gpu_count and replicas must be at least 1")
	case f.FPN == "" || f.Justification == "":
		return bad("fpn and justification are required")
	case len(f.Simulator) == 0:
		return bad("simulator snapshot is required")
	}
	return nil
}

func (a *app) createRequest(w http.ResponseWriter, r *http.Request, u who) error {
	var f requestForm
	if err := decode(r, &f); err != nil {
		return err
	}
	if err := f.validate(); err != nil {
		return err
	}
	var id int64
	err := a.tx(func(tx *sql.Tx) error {
		checks := []struct {
			q    string
			arg  []any
			fail string
		}{
			{"SELECT 1 FROM catalog WHERE id = ? AND kind = 'models' AND status = 'APPROVED'", []any{f.ModelID}, "model_id is not an approved model"},
			{"SELECT 1 FROM catalog WHERE id = ? AND kind = 'gpus' AND status = 'APPROVED'", []any{f.GPUID}, "gpu_id is not an approved GPU"},
			{"SELECT 1 FROM client_fpns WHERE client_id = ? AND fpn = ?", []any{u.clientID, f.FPN}, "fpn is not authorised for your client"},
		}
		for _, c := range checks {
			ok, err := exists(tx, c.q, c.arg...)
			if err != nil {
				return err
			}
			if !ok {
				return bad("%s", c.fail)
			}
		}
		res, err := tx.Exec("INSERT INTO requests(client_id, status, data) VALUES (?, 'SUBMITTED', ?)", u.clientID, mustJSON(f))
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return audit(tx, u, "request", id, "submit", f)
	})
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, map[string]any{"id": id, "status": "SUBMITTED"})
}

// scope is "" for admin and platform (see everything) and the caller's client_id for a client.
func scope(u who) string {
	if u.role == client {
		return u.clientID
	}
	return ""
}

func (a *app) listRequests(w http.ResponseWriter, r *http.Request, u who) error {
	s, st := scope(u), r.URL.Query().Get("status")
	return a.queryJSON(w, `SELECT json_group_array(json_object('id', id, 'client_id', client_id, 'status', status,
		'created_at', created_at, 'data', json(data)) ORDER BY id DESC)
		FROM requests WHERE (? = '' OR client_id = ?) AND (? = '' OR status = ?)`, s, s, st, st)
}

func (a *app) getRequest(w http.ResponseWriter, r *http.Request, u who) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	s := scope(u)
	return a.queryJSON(w, `SELECT json_object('id', id, 'client_id', client_id, 'status', status, 'created_at', created_at,
		'data', json(data), 'timeline', json((SELECT json_group_array(json_object('at', at, 'actor', actor, 'role', role,
			'action', action, 'detail', json(detail)) ORDER BY id) FROM audit WHERE entity = 'request' AND entity_id = requests.id)))
		FROM requests WHERE id = ? AND (? = '' OR client_id = ?)`, id, s, s)
}

func (a *app) transition(w http.ResponseWriter, r *http.Request, u who) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var b moveBody
	if err := decode(r, &b); err != nil {
		return err
	}
	err = a.tx(func(tx *sql.Tx) error {
		var from, owner, pre, raw string
		if err := tx.QueryRow("SELECT status, client_id, pre_delete, data FROM requests WHERE id = ?", id).Scan(&from, &owner, &pre, &raw); err != nil {
			return err
		}
		if u.role == client && owner != u.clientID {
			return sql.ErrNoRows // don't reveal other clients' requests
		}
		if err := checkMove(from, b, pre, u.role); err != nil {
			return err
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return err
		}
		// Kept on the request so the client sees e.g. the rejection reason (PRD A2.1).
		for k, v := range map[string]string{"reason": b.Reason, "fpn_ref": b.FPNRef, "gpu_disposition": b.GPUDisposition} {
			if v != "" {
				data[k] = v
			}
		}
		if b.To == "DELETE_REQUESTED" {
			pre = from
		}
		if _, err := tx.Exec("UPDATE requests SET status = ?, pre_delete = ?, data = ? WHERE id = ?", b.To, pre, mustJSON(data), id); err != nil {
			return err
		}
		return audit(tx, u, "request", id, "transition", struct {
			From string `json:"from"`
			moveBody
		}{from, b})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
