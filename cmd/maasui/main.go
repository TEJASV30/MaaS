// maasui is the MaaS portal: admins add and vet models and manage GPUs; clients request a model on a GPU;
// the admin turns a request into a Helm values file. Go serves a JSON API and the TypeScript UI in web/.
//
//	go run ./cmd/maasui -addr :8090 -scan-cmd /models/hf_fetch_scan.sh -loadtest-cmd <script>
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"sync"
)

// The UI: web/index.html, web/style.css and web/dist/app.js (built from web/src/app.ts by `npm run build` in web/).
//
//go:embed web/index.html web/style.css web/dist/app.js
var webFS embed.FS

// shortcut: two fixed users with the agreed PoC password; replace with the bank's SSO before UAT.
var users = map[string]string{"admin": "admin", "client": "client"} // user -> role

const password = "12345"

type server struct {
	st       *store
	sc       scanner
	mu       sync.Mutex
	sessions map[string]string // token -> user
}

func main() {
	addr := flag.String("addr", ":8090", "listen address")
	data := flag.String("data", "maas_data.json", "data file (tables from DB_Plan.md)")
	var sc scanner
	flag.StringVar(&sc.scanCmd, "scan-cmd", "scripts/hf_fetch_scan_local.sh", "scan script, run as `<cmd> <hf repo> <revision>`; on the jump VM use /models/hf_fetch_scan.sh")
	// shortcut: "true" passes every load test; set -loadtest-cmd to the real load test on the jump VM.
	flag.StringVar(&sc.loadTest, "loadtest-cmd", "true", "load test command, run as `<cmd> <model name>`; exit 0 = pass")
	flag.Parse()
	st, err := openStore(*data)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("MaaS portal on http://localhost%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, newServer(st, sc).routes()))
}

func newServer(st *store, sc scanner) *server {
	return &server{st: st, sc: sc, sessions: map[string]string{}}
}

func (s *server) routes() http.Handler {
	m := http.NewServeMux()
	web, _ := fs.Sub(webFS, "web")
	m.Handle("GET /", http.FileServerFS(web))
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/logout", s.logout)
	m.HandleFunc("GET /api/me", s.api("", func(r *http.Request, u string) (any, error) {
		return map[string]any{"user": u, "admin": users[u] == "admin"}, nil
	}))
	m.HandleFunc("GET /api/models", s.api("", s.listModels))
	m.HandleFunc("POST /api/models", s.api("admin", s.addModel))
	m.HandleFunc("PUT /api/models/{name}/config", s.api("admin", s.saveDefaultConfig))
	m.HandleFunc("POST /api/models/{name}/scan", s.api("admin", s.startScan))
	m.HandleFunc("POST /api/models/{name}/loadtest", s.api("admin", s.startLoadTest))
	m.HandleFunc("GET /api/models/{name}/report", s.report)
	m.HandleFunc("GET /api/model-requests", s.api("", s.listAddRequests))
	m.HandleFunc("POST /api/model-requests", s.api("", s.createAddRequest))
	m.HandleFunc("POST /api/model-requests/{id}/reject", s.api("admin", s.rejectAddRequest))
	m.HandleFunc("GET /api/gpus", s.api("", s.listGPUs))
	m.HandleFunc("PUT /api/gpus", s.api("admin", s.saveGPU))
	m.HandleFunc("GET /api/variables", s.api("", s.listVariables))
	m.HandleFunc("POST /api/variables", s.api("admin", s.addVariable))
	m.HandleFunc("POST /api/variables/toggle", s.api("admin", s.toggleVariable))
	m.HandleFunc("GET /api/requests", s.api("", s.listRequests))
	m.HandleFunc("POST /api/requests/check-gpu", s.api("", s.checkGPU))
	m.HandleFunc("POST /api/requests", s.api("", s.createRequest))
	m.HandleFunc("GET /api/requests/{id}", s.api("", s.getRequest))
	m.HandleFunc("PUT /api/requests/{id}", s.api("", s.updateRequest))
	m.HandleFunc("POST /api/requests/{id}/yaml", s.api("admin", s.createYAML))
	return m
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in)
	u := strings.ToLower(strings.TrimSpace(in.Username))
	if _, ok := users[u]; !ok || subtle.ConstantTimeCompare([]byte(in.Password), []byte(password)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Wrong username or password."})
		return
	}
	b := make([]byte, 16)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	s.mu.Lock()
	s.sessions[tok] = u
	s.mu.Unlock()
	// SameSite=Strict keeps other sites from calling the API as the user.
	http.SetCookie(w, &http.Cookie{Name: "maas", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "admin": users[u] == "admin"})
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("maas"); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "maas", Path: "/", MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

type httpErr struct {
	code int
	msg  string
}

func (e httpErr) Error() string { return e.msg }

var errNotFound = httpErr{http.StatusNotFound, "not found"}

func (s *server) user(r *http.Request) string {
	c, err := r.Cookie("maas")
	if err != nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[c.Value]
}

// api runs h for a logged-in user (an admin, when role is "admin") and writes its result or error as JSON.
func (s *server) api(role string, h func(r *http.Request, u string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.user(r)
		switch {
		case u == "":
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Please log in."})
			return
		case role != "" && users[u] != role:
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Admins only."})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		v, err := h(r, u)
		var he httpErr
		switch {
		case errors.As(err, &he):
			writeJSON(w, he.code, map[string]string{"error": he.msg})
		case err != nil:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		default:
			writeJSON(w, http.StatusOK, v)
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return httpErr{http.StatusBadRequest, "bad request body: " + err.Error()}
	}
	return nil
}
