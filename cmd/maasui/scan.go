package main

import (
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
)

var (
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	revRe    = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	reportRe = regexp.MustCompile(`(?m)^HTML\s*:\s*(\S+)`) // hf_fetch_scan.sh's last lines: "HTML  : <path>"
)

// scanner runs the jump VM's scripts. No shell: repo and revision are passed as arguments, so they can't inject commands.
type scanner struct {
	scanCmd  string // /models/hf_fetch_scan.sh, run as `<scanCmd> <repo> <revision>`
	loadTest string // run as `<loadTest> <model name>`; exit 0 = pass
}

// scan returns garuda's HTML report path and the script's output.
func (s scanner) scan(repo, rev string) (string, string, error) {
	if s.scanCmd == "" {
		return "", "", fmt.Errorf("no scan script set; start the portal with -scan-cmd /models/hf_fetch_scan.sh")
	}
	out, err := exec.Command(s.scanCmd, repo, rev).CombinedOutput()
	if err != nil {
		return "", string(out), fmt.Errorf("%s: %w", s.scanCmd, err)
	}
	m := reportRe.FindSubmatch(out)
	if m == nil {
		return "", string(out), fmt.Errorf("the script finished but printed no \"HTML  : <report>\" line")
	}
	return string(m[1]), string(out), nil
}

func (s scanner) runLoadTest(name string) (string, error) {
	if s.loadTest == "" {
		return "", fmt.Errorf("no load test command set; start the portal with -loadtest-cmd")
	}
	out, err := exec.Command(s.loadTest, name).CombinedOutput()
	return string(out), err
}

// tail keeps the end of a log, where the error is.
func tail(s string) string {
	const n = 4000
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}

// report serves a model's garuda HTML report: to admins always, to clients once the model is AVAILABLE.
func (s *server) report(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u == "" {
		http.Error(w, "Please log in.", http.StatusUnauthorized)
		return
	}
	var path string
	s.st.view(func(d *Data) {
		if m := d.model(r.PathValue("name")); m != nil && (users[u] == "admin" || m.Status == "AVAILABLE") {
			path = m.ScanReport
		}
	})
	if path == "" {
		http.Error(w, "No scan report for this model.", http.StatusNotFound)
		return
	}
	// The report is third-party HTML: sandbox it so its scripts get an opaque origin and can't call the portal API.
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-popups")
	http.ServeFile(w, r, path) // path came from the scan script, never from the request
}
