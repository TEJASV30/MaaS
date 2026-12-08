package main

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var (
	varNameRe  = regexp.MustCompile(`^[a-zA-Z][A-Za-z0-9]*$`)     // vllm keys are camelCase, like maxModelLen
	flagNameRe = regexp.MustCompile(`^--[a-z0-9]+(-[a-z0-9]+)*$`) // extraArgs flags, like --kv-cache-dtype
)

// ---- models: admin adds and vets; clients see AVAILABLE ones ----

type modelRow struct {
	Model
	DefaultConfig string `json:"default_config,omitempty"`
}

func (s *server) listModels(r *http.Request, u string) (any, error) {
	admin := users[u] == "admin"
	rows := []modelRow{}
	s.st.view(func(d *Data) {
		for _, m := range d.Models {
			switch {
			case admin:
				row := modelRow{Model: m}
				if dc := d.defaultConfig(m.Name); dc != nil {
					row.DefaultConfig = dc.Metadata
				}
				rows = append(rows, row)
			case m.Status == "AVAILABLE":
				rows = append(rows, modelRow{Model: Model{Name: m.Name, ScanReport: m.ScanReport, Status: m.Status}})
			}
		}
	})
	return rows, nil
}

func (s *server) addModel(r *http.Request, u string) (any, error) {
	var in struct {
		Repo, Revision, Metadata string
		RequestID                string `json:"request_id"` // the client's addition request this answers, if any
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	repo, rev := strings.TrimSpace(in.Repo), strings.TrimSpace(in.Revision)
	if rev == "" {
		rev = "main"
	}
	switch {
	case !repoRe.MatchString(repo):
		return nil, fmt.Errorf("HF repo id must look like org/model")
	case !revRe.MatchString(rev):
		return nil, fmt.Errorf("revision must be a tag, branch or commit")
	}
	if err := checkDefaultConfig(in.Metadata); err != nil {
		return nil, err
	}
	name := strings.ReplaceAll(repo, "/", "__") // the folder name hf_fetch_scan.sh uses
	return nil, s.st.update(func(d *Data) error {
		if d.model(name) != nil {
			return fmt.Errorf("model %s already exists", name)
		}
		var ar *ModelAddRequest
		if in.RequestID != "" {
			if ar = d.addRequest(in.RequestID); ar == nil || ar.Status != "PENDING" {
				return fmt.Errorf("model request %s is not pending", in.RequestID)
			}
		}
		d.Models = append(d.Models, Model{Name: name, Status: "ADDED", HFRepo: repo, Revision: rev})
		if ar != nil {
			ar.Status = "ADDED"
		}
		d.DefaultConfigs = append(d.DefaultConfigs, DefaultConfig{ModelName: name, Metadata: in.Metadata})
		return nil
	})
}

func (s *server) saveDefaultConfig(r *http.Request, u string) (any, error) {
	var in struct{ Metadata string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if err := checkDefaultConfig(in.Metadata); err != nil {
		return nil, err
	}
	return nil, s.st.update(func(d *Data) error {
		dc := d.defaultConfig(r.PathValue("name"))
		if dc == nil {
			return errNotFound
		}
		dc.Metadata = in.Metadata
		return nil
	})
}

// setStatus moves a model to `to` if it's in one of `from`; returns the model as it was before.
func (s *server) setStatus(name, to string, from ...string) (Model, error) {
	var m Model
	err := s.st.update(func(d *Data) error {
		p := d.model(name)
		if p == nil {
			return errNotFound
		}
		if !contains(from, p.Status) {
			return httpErr{http.StatusConflict, fmt.Sprintf("%s is %s; this step needs %s", name, p.Status, strings.Join(from, " or "))}
		}
		m = *p
		p.Status = to
		return nil
	})
	return m, err
}

func (s *server) finish(name string, f func(m *Model)) {
	s.st.update(func(d *Data) error {
		if m := d.model(name); m != nil {
			f(m)
		}
		return nil
	})
}

func (s *server) startScan(r *http.Request, u string) (any, error) {
	name := r.PathValue("name")
	m, err := s.setStatus(name, "SCANNING", "ADDED", "SCAN_FAILED", "SCAN_PASSED", "LOAD_TEST_FAILED", "AVAILABLE")
	if err != nil {
		return nil, err
	}
	go func() {
		report, out, err := s.sc.scan(m.HFRepo, m.Revision)
		s.finish(name, func(p *Model) {
			if err != nil {
				p.Status, p.Detail = "SCAN_FAILED", tail(out+"\nERROR: "+err.Error())
				return
			}
			p.Status, p.ScanReport, p.Detail = "SCAN_PASSED", report, tail(out)
		})
	}()
	return nil, nil
}

func (s *server) startLoadTest(r *http.Request, u string) (any, error) {
	name := r.PathValue("name")
	if _, err := s.setStatus(name, "LOAD_TESTING", "SCAN_PASSED", "LOAD_TEST_FAILED"); err != nil {
		return nil, err
	}
	go func() {
		out, err := s.sc.runLoadTest(name)
		s.finish(name, func(p *Model) {
			if err != nil {
				p.Status, p.Detail = "LOAD_TEST_FAILED", tail(out+"\nERROR: "+err.Error())
				return
			}
			p.Status, p.Detail = "AVAILABLE", tail(out)
		})
	}()
	return nil, nil
}

// ---- GPUs and node pools ----

func (s *server) listGPUs(r *http.Request, u string) (any, error) {
	gs := []GPU{}
	s.st.view(func(d *Data) { gs = append(gs, d.GPUs...) })
	return gs, nil
}

func (s *server) saveGPU(r *http.Request, u string) (any, error) {
	var g GPU
	if err := readJSON(r, &g); err != nil {
		return nil, err
	}
	g.Name, g.Nodepool, g.MaxMemory, g.MaxCPU = strings.TrimSpace(g.Name), strings.TrimSpace(g.Nodepool), strings.TrimSpace(g.MaxMemory), strings.TrimSpace(g.MaxCPU)
	switch {
	case !revRe.MatchString(g.Name):
		return nil, fmt.Errorf("GPU name may only use letters, digits, - _ .")
	case !revRe.MatchString(g.Nodepool):
		return nil, fmt.Errorf("node pool is required (letters, digits, - _ .)")
	}
	if _, ok := memMi(g.MaxMemory); g.MaxMemory != "" && !ok {
		return nil, fmt.Errorf("max memory must look like 64Gi")
	}
	if n, err := strconv.Atoi(g.MaxCPU); g.MaxCPU != "" && (err != nil || n < 1) {
		return nil, fmt.Errorf("max cpu must be a whole number")
	}
	if err := checkYAMLBlock("GPU metadata", g.Metadata); err != nil {
		return nil, err
	}
	return nil, s.st.update(func(d *Data) error {
		if p := d.gpu(g.Name); p != nil {
			*p = g
		} else {
			d.GPUs = append(d.GPUs, g)
		}
		return nil
	})
}

// ---- variables: which vllm keys and extraArgs flags clients may set ----

func (s *server) listVariables(r *http.Request, u string) (any, error) {
	vs := []Variable{}
	s.st.view(func(d *Data) {
		for _, v := range d.Variables {
			if users[u] == "admin" || v.Open {
				vs = append(vs, v)
			}
		}
	})
	return vs, nil
}

func (s *server) addVariable(r *http.Request, u string) (any, error) {
	var v Variable
	if err := readJSON(r, &v); err != nil {
		return nil, err
	}
	v.Name, v.Open = strings.TrimSpace(v.Name), false
	switch {
	case v.Kind == "vllm" && !varNameRe.MatchString(v.Name):
		return nil, fmt.Errorf("vllm keys are camelCase like the chart's, e.g. maxModelLen")
	case v.Kind == "extraArg" && !flagNameRe.MatchString(v.Name):
		return nil, fmt.Errorf("extraArgs flags look like --kv-cache-dtype")
	case v.Kind != "vllm" && v.Kind != "extraArg":
		return nil, fmt.Errorf("kind must be vllm or extraArg")
	}
	return nil, s.st.update(func(d *Data) error {
		for _, x := range d.Variables {
			if x.Name == v.Name {
				return fmt.Errorf("%s already exists", v.Name)
			}
		}
		d.Variables = append(d.Variables, v)
		return nil
	})
}

func (s *server) toggleVariable(r *http.Request, u string) (any, error) {
	var in struct{ Name string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	return nil, s.st.update(func(d *Data) error {
		for i := range d.Variables {
			if d.Variables[i].Name == in.Name {
				d.Variables[i].Open = !d.Variables[i].Open
				return nil
			}
		}
		return errNotFound
	})
}

// ---- requests ----

func (s *server) listRequests(r *http.Request, u string) (any, error) {
	rs := []Request{}
	s.st.view(func(d *Data) {
		for _, q := range d.Requests {
			if users[u] == "admin" || q.Username == u {
				rs = append(rs, q)
			}
		}
	})
	return rs, nil
}

// merge applies the user's input to a copy of old. Variables the user may not set keep old's values,
// and keys that aren't variables are dropped.
func merge(d *Data, in, old Request, admin bool) Request {
	q := old
	t := strings.TrimSpace
	q.GPU, q.GPUCount, q.Memory, q.CPU = t(in.GPU), t(in.GPUCount), t(in.Memory), t(in.CPU)
	q.Model, q.UseCase, q.DummyFPN = t(in.Model), t(in.UseCase), t(in.DummyFPN)
	q.ServedName, q.Fullname = t(in.ServedName), t(in.Fullname)
	q.Vllm, q.ExtraArgs = map[string]string{}, map[string]string{}
	for _, v := range d.Variables {
		dst, src, prev := q.Vllm, in.Vllm, old.Vllm
		if v.Kind == "extraArg" {
			dst, src, prev = q.ExtraArgs, in.ExtraArgs, old.ExtraArgs
		}
		val := prev[v.Name]
		if admin || v.Open {
			val = t(src[v.Name])
		}
		if val != "" {
			dst[v.Name] = val
		}
	}
	q.DefaultFlag = "no"
	if len(q.Vllm) == 0 && len(q.ExtraArgs) == 0 {
		q.DefaultFlag = "yes" // nothing set: the model's defaults alone
	}
	return q
}

// checkGPU validates the GPU step before the client moves on to the model step.
func (s *server) checkGPU(r *http.Request, u string) (any, error) {
	var in Request
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	var err error
	s.st.view(func(d *Data) { err = validateGPU(d, merge(d, in, Request{}, false)) })
	return nil, err
}

func (s *server) createRequest(r *http.Request, u string) (any, error) {
	var in Request
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	var q Request
	err := s.st.update(func(d *Data) error {
		q = merge(d, in, Request{Username: u, Status: "SUBMITTED"}, users[u] == "admin")
		if err := validateRequest(d, q); err != nil {
			return err
		}
		q.ID = fmt.Sprintf("REQ-%04d", d.NextID)
		d.NextID++
		d.Requests = append(d.Requests, q)
		return nil
	})
	return q, err
}

// owned finds a request the user may see: their own, or any for an admin.
func owned(d *Data, id, u string) *Request {
	if p := d.request(id); p != nil && (users[u] == "admin" || p.Username == u) {
		return p
	}
	return nil
}

func (s *server) getRequest(r *http.Request, u string) (any, error) {
	var q *Request
	s.st.view(func(d *Data) {
		if p := owned(d, r.PathValue("id"), u); p != nil {
			c := *p
			q = &c
		}
	})
	if q == nil {
		return nil, errNotFound
	}
	return q, nil
}

func (s *server) updateRequest(r *http.Request, u string) (any, error) {
	var in Request
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	var q Request
	err := s.st.update(func(d *Data) error {
		p := owned(d, r.PathValue("id"), u)
		if p == nil {
			return errNotFound
		}
		if users[u] != "admin" && p.Status != "SUBMITTED" {
			return httpErr{http.StatusConflict, "The YAML is already created; ask an admin to change this request."}
		}
		q = merge(d, in, *p, users[u] == "admin")
		if err := validateRequest(d, q); err != nil {
			return err
		}
		q.Status, q.YAML = "SUBMITTED", "" // changed, so the YAML has to be created again
		*p = q
		return nil
	})
	return q, err
}

func (s *server) createYAML(r *http.Request, u string) (any, error) {
	var q Request
	err := s.st.update(func(d *Data) error {
		p := d.request(r.PathValue("id"))
		if p == nil {
			return errNotFound
		}
		if err := validateRequest(d, *p); err != nil {
			return err
		}
		dc := d.defaultConfig(p.Model)
		if dc == nil {
			return fmt.Errorf("model %s has no default config", p.Model)
		}
		p.YAML = renderYAML(*p, *dc, *d.gpu(p.GPU), d.Variables)
		p.Status = "YAML_CREATED"
		q = *p
		return nil
	})
	return q, err
}

// ---- model addition requests: a client asks for a model, the admin adds or rejects it ----

func (s *server) listAddRequests(r *http.Request, u string) (any, error) {
	out := []ModelAddRequest{}
	s.st.view(func(d *Data) {
		for _, a := range d.AddRequests {
			if users[u] == "admin" || a.Username == u {
				out = append(out, a)
			}
		}
	})
	return out, nil
}

func (s *server) createAddRequest(r *http.Request, u string) (any, error) {
	var in ModelAddRequest
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	name, pref := strings.TrimSpace(in.ModelName), strings.TrimSpace(in.PreferredName)
	switch {
	case name == "" || len(name) > 120 || strings.ContainsAny(name, "\n\r"):
		return nil, fmt.Errorf("model name is required, one line, e.g. Qwen3-Embedding-8B")
	case !plainRe.MatchString(pref):
		return nil, fmt.Errorf("team name is required: letters, digits and - _ . / only, e.g. lea-qwen3-embed")
	}
	var a ModelAddRequest
	err := s.st.update(func(d *Data) error {
		for _, m := range d.Models { // catalog names are org__Model; match the model part, ignoring case
			if _, short, _ := strings.Cut(m.Name, "__"); strings.EqualFold(short, name) || strings.EqualFold(m.HFRepo, name) {
				return fmt.Errorf("%s is already in the catalog as %s", name, m.Name)
			}
		}
		d.NextAddID++
		a = ModelAddRequest{ID: fmt.Sprintf("MOD-%04d", d.NextAddID), Username: u, ModelName: name, PreferredName: pref, Status: "PENDING"}
		d.AddRequests = append(d.AddRequests, a)
		return nil
	})
	return a, err
}

func (s *server) rejectAddRequest(r *http.Request, u string) (any, error) {
	return nil, s.st.update(func(d *Data) error {
		a := d.addRequest(r.PathValue("id"))
		if a == nil {
			return errNotFound
		}
		if a.Status != "PENDING" {
			return httpErr{http.StatusConflict, a.ID + " is already " + a.Status}
		}
		a.Status = "REJECTED"
		return nil
	})
}
