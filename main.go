package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
)

func main() {
	db, err := openDB(env("MAAS_DB", "maas.db"))
	if err != nil {
		log.Fatal(err)
	}
	addr := env("MAAS_ADDR", ":8080")
	log.Printf("MaaS API on %s", addr)
	log.Fatal(http.ListenAndServe(addr, routes(db)))
}

func routes(db *sql.DB) http.Handler {
	a := &app{db}
	m := http.NewServeMux()
	m.HandleFunc("GET /catalog/{kind}", serve(a.listCatalog))
	m.HandleFunc("POST /catalog/{kind}", serve(a.createCatalog, admin))
	m.HandleFunc("PUT /catalog/{kind}/{id}", serve(a.updateCatalog, admin))
	m.HandleFunc("POST /catalog/{kind}/{id}/status", serve(a.setCatalogStatus, admin))
	m.HandleFunc("PUT /clients/{client}/fpns/{fpn}", serve(a.grantFPN, admin))
	m.HandleFunc("POST /requests", serve(a.createRequest, client))
	m.HandleFunc("GET /requests", serve(a.listRequests))
	m.HandleFunc("GET /requests/{id}", serve(a.getRequest))
	m.HandleFunc("POST /requests/{id}/transition", serve(a.transition))
	m.HandleFunc("GET /audit", serve(a.listAudit, admin))
	return m
}

type app struct{ db *sql.DB }

type who struct {
	user, clientID string
	role           role
}

// shortcut: trusts identity headers from the caller; replace with SSO/JWT before anyone but devs can reach the server.
func whoFrom(r *http.Request) (who, error) {
	u := who{user: r.Header.Get("X-User"), clientID: r.Header.Get("X-Client-ID"), role: role(r.Header.Get("X-Role"))}
	switch {
	case u.user == "":
		return u, httpErr{401, "missing X-User"}
	case u.role != admin && u.role != client && u.role != platform:
		return u, httpErr{401, "X-Role must be admin, client or platform"}
	case u.role == client && u.clientID == "":
		return u, httpErr{401, "client needs X-Client-ID"}
	}
	return u, nil
}

type handler func(w http.ResponseWriter, r *http.Request, u who) error

type httpErr struct {
	code int
	msg  string
}

func (e httpErr) Error() string { return e.msg }

func bad(f string, a ...any) error { return httpErr{400, fmt.Sprintf(f, a...)} }

// serve authenticates, checks the role (any role if none given) and turns errors into HTTP codes.
func serve(f handler, roles ...role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := whoFrom(r)
		if err == nil && len(roles) > 0 && !slices.Contains(roles, u.role) {
			err = httpErr{403, "forbidden"}
		}
		if err == nil {
			err = f(w, r, u)
		}
		if err == nil {
			return
		}
		var he httpErr
		switch {
		case errors.As(err, &he):
		case errors.Is(err, sql.ErrNoRows):
			he = httpErr{404, "not found"}
		default:
			log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
			he = httpErr{500, "internal error"}
		}
		http.Error(w, he.msg, he.code)
	}
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v); err != nil {
		return bad("bad JSON: %v", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	return json.NewEncoder(w).Encode(v)
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, sql.ErrNoRows
	}
	return id, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
