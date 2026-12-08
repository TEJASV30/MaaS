package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRequestFlow(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(routes(db))
	defer srv.Close()

	step := func(want int, role, clientID, method, path, body string) string {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("X-User", "u-"+role+clientID)
		req.Header.Set("X-Role", role)
		req.Header.Set("X-Client-ID", clientID)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s as %s: want %d, got %d: %s", method, path, role, want, res.StatusCode, b)
		}
		return string(b)
	}

	// Catalog: publish blocked until required fields exist; clients only see APPROVED.
	step(201, "admin", "", "POST", "/catalog/models", `{"name":"llama"}`) // id 1
	step(400, "admin", "", "POST", "/catalog/models/1/status", `{"status":"APPROVED"}`)
	step(204, "admin", "", "PUT", "/catalog/models/1", `{"name":"llama","vram_required_gb":140}`)
	if strings.Contains(step(200, "client", "acme", "GET", "/catalog/models", ""), "llama") {
		t.Fatal("client sees DRAFT model")
	}
	step(204, "admin", "", "POST", "/catalog/models/1/status", `{"status":"APPROVED"}`)
	step(201, "admin", "", "POST", "/catalog/gpus", `{"name":"H100","vram_per_gpu_gb":80,"hourly_cost_usd":4}`) // id 2
	step(204, "admin", "", "POST", "/catalog/gpus/2/status", `{"status":"APPROVED"}`)
	step(403, "client", "acme", "POST", "/catalog/models", `{"name":"x"}`)
	step(400, "admin", "", "PUT", "/catalog/models/1", `{"name":"llama"}`) // approved entry can't lose vram

	// Request: FPN must be granted to the client.
	form := `{"model_id":1,"gpu_id":2,"cloud":"aws","gpu_count":2,"replicas":1,"fpn":"FPN-1","env":"dev","justification":"x","simulator":{"monthly_usd":5000}}`
	step(400, "client", "acme", "POST", "/requests", form)
	step(204, "admin", "", "PUT", "/clients/acme/fpns/FPN-1", "")
	step(201, "client", "acme", "POST", "/requests", form) // id 1

	// Other clients can neither see nor touch it.
	step(404, "client", "other", "GET", "/requests/1", "")
	step(404, "client", "other", "POST", "/requests/1/transition", `{"to":"CANCELLED"}`)
	if strings.Contains(step(200, "client", "other", "GET", "/requests", ""), "acme") {
		t.Fatal("other client lists acme's request")
	}

	step(204, "admin", "", "POST", "/requests/1/transition", `{"to":"FPN_IN_REVIEW"}`)
	step(400, "admin", "", "POST", "/requests/1/transition", `{"to":"FPN_APPROVED"}`)
	step(204, "admin", "", "POST", "/requests/1/transition", `{"to":"FPN_APPROVED","fpn_ref":"T-9"}`)
	step(409, "client", "acme", "POST", "/requests/1/transition", `{"to":"CANCELLED"}`)
	if got := step(200, "client", "acme", "GET", "/requests/1", ""); !strings.Contains(got, `"to":"FPN_APPROVED"`) {
		t.Fatalf("timeline missing transition: %s", got)
	}
	step(403, "client", "acme", "GET", "/audit", "")
	step(200, "admin", "", "GET", "/audit", "")
}
