package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTest(t *testing.T, sc scanner) *httptest.Server {
	st, err := openStore(filepath.Join(t.TempDir(), "data.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newServer(st, sc).routes())
	t.Cleanup(srv.Close)
	return srv
}

type client struct {
	t   *testing.T
	c   *http.Client
	url string
}

func login(t *testing.T, srv *httptest.Server, user string) client {
	jar, _ := cookiejar.New(nil)
	c := client{t, &http.Client{Jar: jar}, srv.URL}
	if code, _ := c.do("POST", "/api/login", map[string]string{"username": user, "password": "12345"}); code != 200 {
		t.Fatalf("login %s: %d", user, code)
	}
	return c
}

func (c client) do(method, path string, body any) (int, string) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.url+path, r)
	resp, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestLoginAndUI(t *testing.T) {
	srv := newTest(t, scanner{})
	resp, _ := http.Post(srv.URL+"/api/login", "application/json", strings.NewReader(`{"username":"admin","password":"nope"}`))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", resp.StatusCode)
	}
	if resp, _ := http.Get(srv.URL + "/api/requests"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no session: %d", resp.StatusCode)
	}
	for _, p := range []string{"/", "/dist/app.js", "/style.css"} {
		if resp, _ := http.Get(srv.URL + p); resp.StatusCode != 200 {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
}

// A client requests bge-m3; a closed variable they send is dropped; the admin creates the YAML.
func TestRequestToYAML(t *testing.T) {
	srv := newTest(t, scanner{})
	cl, ad := login(t, srv, "client"), login(t, srv, "admin")

	if code, _ := cl.do("POST", "/api/models", map[string]string{"repo": "a/b"}); code != http.StatusForbidden {
		t.Fatalf("client added a model: %d", code)
	}
	req := map[string]any{"gpu": "L4", "gpu_count": "1", "model_name": "BAAI__bge-m3", "usecasename": "search", "dummy_fpn": "FPN-1",
		"served_name": "BAAI/bge-m3", "fullname_override": "search-bge-m3",
		"vllm":       map[string]string{"maxModelLen": "8192", "gpuMemoryUtilization": `"0.85"`, "rootPath": "/hacked", "notAVariable": "x"},
		"extra_args": map[string]string{"--dtype": "float16", "--hf-overrides": `{"a": 1}`, "--runner": "pooling"}}
	code, body := cl.do("POST", "/api/requests", req)
	if code != 200 || !strings.Contains(body, `"request_id":"REQ-0001"`) || !strings.Contains(body, `"default_flag":"no"`) {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, _ := cl.do("POST", "/api/requests/REQ-0001/yaml", nil); code != http.StatusForbidden {
		t.Fatal("client created YAML")
	}
	code, body = ad.do("POST", "/api/requests/REQ-0001/yaml", nil)
	var q Request
	json.Unmarshal([]byte(body), &q)
	if code != 200 || q.Status != "YAML_CREATED" {
		t.Fatalf("yaml: %d %s", code, body)
	}
	for _, want := range []string{
		"fullnameOverride: search-bge-m3\nnamespace: litellm-uat\n",
		"model:\n  servedName: BAAI/bge-m3\n  path: bge-m3\n",
		"bucket: gs://embeddings-model/huggingface",
		"nodeSelector:\n  cloud.google.com/gke-nodepool: gpu-l4-vllm-bge-m3\n",
		"tolerations:",
		"limits:\n    nvidia.com/gpu: \"1\"",
		"  maxModelLen: 8192\n  gpuMemoryUtilization: \"0.85\"\n  extraArgs:\n" +
			"    - \"--dtype\"\n    - \"float16\"\n    - \"--runner\"\n    - \"pooling\"\n    - \"--hf-overrides\"\n    - '{\"a\": 1}'\n",
	} {
		if !strings.Contains(q.YAML, want) {
			t.Errorf("YAML missing %q:\n%s", want, q.YAML)
		}
	}
	if strings.Contains(q.YAML, "hacked") || strings.Contains(q.YAML, "notAVariable") {
		t.Error("closed or unknown variable reached the YAML")
	}
	for k, v := range map[string]string{"served_name": "", "fullname_override": "Bad_Name"} {
		bad := map[string]any{}
		for k2, v2 := range req {
			bad[k2] = v2
		}
		bad[k] = v
		if code, _ := cl.do("POST", "/api/requests", bad); code != 400 {
			t.Errorf("%s %q accepted", k, v)
		}
	}
	if code, _ := cl.do("PUT", "/api/requests/REQ-0001", req); code != http.StatusConflict {
		t.Errorf("client edited a request after its YAML was created: %d", code)
	}
	if code, _ := login(t, srv, "client").do("GET", "/api/requests/REQ-0002", nil); code != http.StatusNotFound {
		t.Error("missing request found")
	}
}

func TestFlagAlone(t *testing.T) {
	y := renderYAML(Request{GPUCount: "1", ExtraArgs: map[string]string{"--enforce-eager": "true"}},
		DefaultConfig{Metadata: "namespace: x"}, GPU{Nodepool: "p"}, []Variable{{Name: "--enforce-eager", Kind: "extraArg"}})
	if !strings.Contains(y, "  extraArgs:\n    - \"--enforce-eager\"\n") || strings.Contains(y, `"true"`) {
		t.Fatalf("got:\n%s", y)
	}
}

func TestGPULimits(t *testing.T) {
	cl := login(t, newTest(t, scanner{}), "client")
	for name, r := range map[string]map[string]string{
		"too much memory": {"gpu": "RTX-PRO-6000", "gpu_count": "1", "memory": "128Gi"},
		"too much cpu":    {"gpu": "RTX-PRO-6000", "gpu_count": "1", "cpu": "64"},
		"unknown gpu":     {"gpu": "H100", "gpu_count": "1"},
		"bad count":       {"gpu": "L4", "gpu_count": "two"},
	} {
		if code, _ := cl.do("POST", "/api/requests/check-gpu", r); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, body := cl.do("POST", "/api/requests/check-gpu", map[string]string{"gpu": "RTX-PRO-6000", "gpu_count": "1", "memory": "64Gi", "cpu": "32"}); code != 200 {
		t.Errorf("valid GPU choice rejected: %s", body)
	}
}

// fakeScript writes a stand-in for hf_fetch_scan.sh that checks its arguments like the real one gets them.
func fakeScript(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "scan.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// Add model -> scan -> load test -> visible to clients.
func TestModelVetting(t *testing.T) {
	rep := filepath.Join(t.TempDir(), "scan_report.html")
	os.WriteFile(rep, []byte("<h1>garuda: 0 findings</h1>"), 0o600)
	scan := fakeScript(t, `[ "$1" = org/new-model ] && [ "$2" = v1 ] || { echo "bad args: $*"; exit 2; }
echo "HTML  : `+rep+`"`)
	srv := newTest(t, scanner{scanCmd: scan, loadTest: "true"})
	ad, cl := login(t, srv, "admin"), login(t, srv, "client")
	if code, body := ad.do("POST", "/api/models", map[string]string{"repo": "org/new-model", "revision": "v1", "metadata": "namespace: litellm-uat"}); code != 200 {
		t.Fatalf("add: %s", body)
	}
	if _, body := cl.do("GET", "/api/models", nil); strings.Contains(body, "new-model") {
		t.Fatal("client sees a model that isn't vetted")
	}
	if code, _ := ad.do("POST", "/api/models/org__new-model/loadtest", nil); code != http.StatusConflict {
		t.Fatal("load test ran before the scan")
	}
	ad.do("POST", "/api/models/org__new-model/scan", nil)
	waitStatus(t, ad, "org__new-model", "SCAN_PASSED")
	if code, body := ad.do("GET", "/api/models/org__new-model/report", nil); code != 200 || !strings.Contains(body, "0 findings") {
		t.Fatalf("admin can't view the report: %d %s", code, body)
	}
	if code, _ := cl.do("GET", "/api/models/org__new-model/report", nil); code != 404 {
		t.Fatal("client sees the report of a model that isn't vetted")
	}
	ad.do("POST", "/api/models/org__new-model/loadtest", nil)
	waitStatus(t, ad, "org__new-model", "AVAILABLE")
	if code, body := cl.do("GET", "/api/models/org__new-model/report", nil); code != 200 || !strings.Contains(body, "0 findings") {
		t.Fatalf("client can't view the report: %d %s", code, body)
	}
	if _, body := cl.do("GET", "/api/models", nil); !strings.Contains(body, "org__new-model") || !strings.Contains(body, "scan_report.html") {
		t.Fatalf("vetted model not shown to client with its report: %s", body)
	}
	for _, meta := range []string{"vllm:\n  maxModelLen: 1", "model:\n  servedName: x", "fullnameOverride: x"} {
		if code, _ := ad.do("POST", "/api/models", map[string]string{"repo": "org/bad", "metadata": meta}); code != 400 {
			t.Errorf("default config %q was accepted", meta)
		}
	}
}

// The preloaded models carry their HF repo, so they can be rescanned; a failing script leaves SCAN_FAILED with its output.
func TestScanFailure(t *testing.T) {
	srv := newTest(t, scanner{scanCmd: fakeScript(t, `echo "pulling $1 @ $2"; echo "podman: not found" >&2; exit 127`)})
	ad := login(t, srv, "admin")
	ad.do("POST", "/api/models/BAAI__bge-m3/scan", nil)
	m := waitStatus(t, ad, "BAAI__bge-m3", "SCAN_FAILED")
	if !strings.Contains(m.Detail, "pulling BAAI/bge-m3 @ main") || !strings.Contains(m.Detail, "podman: not found") {
		t.Fatalf("detail: %q", m.Detail)
	}
}

func waitStatus(t *testing.T, c client, name, want string) Model {
	for i := 0; i < 100; i++ {
		_, body := c.do("GET", "/api/models", nil)
		var ms []Model
		json.Unmarshal([]byte(body), &ms)
		for _, m := range ms {
			if m.Name == name && m.Status == want {
				return m
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never reached %s", name, want)
	return Model{}
}

// A client asks for a model under their preferred name; the admin adds it from that request.
func TestModelAdditionRequest(t *testing.T) {
	srv := newTest(t, scanner{})
	cl, ad := login(t, srv, "client"), login(t, srv, "admin")
	if code, _ := cl.do("POST", "/api/model-requests", map[string]string{"model_name": "bge-m3", "preferred_name": "x"}); code != 400 {
		t.Error("request for a model already in the catalog was accepted")
	}
	if code, _ := cl.do("POST", "/api/model-requests", map[string]string{"model_name": "New Model 8B", "preferred_name": ""}); code != 400 {
		t.Error("request without a preferred name was accepted")
	}
	code, body := cl.do("POST", "/api/model-requests", map[string]string{"model_name": "New Model 8B", "preferred_name": "team-new"})
	if code != 200 || !strings.Contains(body, `"request_id":"MOD-0001"`) {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, _ := cl.do("POST", "/api/model-requests/MOD-0001/reject", nil); code != http.StatusForbidden {
		t.Error("client rejected a request")
	}
	if _, body := login(t, srv, "admin").do("GET", "/api/model-requests", nil); !strings.Contains(body, `"preferred_name":"team-new"`) {
		t.Fatalf("admin can't see it: %s", body)
	}
	if code, body := ad.do("POST", "/api/models", map[string]string{"repo": "org/new", "metadata": "namespace: x", "request_id": "MOD-0001"}); code != 200 {
		t.Fatalf("add: %s", body)
	}
	if _, body := cl.do("GET", "/api/model-requests", nil); !strings.Contains(body, `"status":"ADDED"`) {
		t.Errorf("request not marked ADDED: %s", body)
	}
	if code, _ := ad.do("POST", "/api/model-requests/MOD-0001/reject", nil); code != http.StatusConflict {
		t.Error("rejected a request that was already added")
	}
}
