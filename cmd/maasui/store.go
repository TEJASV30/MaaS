package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sync"
)

// Tables from DB_Plan.md.
type Model struct {
	Name       string `json:"name"`
	ScanReport string `json:"scan_report"`
	Status     string `json:"status"`
	HFRepo     string `json:"hf_repo,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type DefaultConfig struct {
	ModelName string `json:"model_name"`
	Metadata  string `json:"metadata"`
}

type GPU struct {
	Name      string `json:"gpuname"`
	MaxMemory string `json:"max_memory"`
	MaxCPU    string `json:"max_cpu"`
	Metadata  string `json:"gpu_metadata"`
	Nodepool  string `json:"nodepool"`
}

// Variable is a setting a request can fill: a vllm.* key, or an extraArgs flag such as --dtype.
type Variable struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // vllm | extraArg
	Open bool   `json:"open"` // clients may set it
}

type Request struct {
	ID          string            `json:"request_id"`
	Username    string            `json:"uname"`
	UseCase     string            `json:"usecasename"`
	Model       string            `json:"model_name"`
	ServedName  string            `json:"served_name"`       // model.servedName, e.g. lea-qwen3-35b-a3b
	Fullname    string            `json:"fullname_override"` // fullnameOverride; empty = chart default
	GPU         string            `json:"gpu"`
	GPUCount    string            `json:"gpu_count"`
	Memory      string            `json:"memory"`
	CPU         string            `json:"cpu"`
	Vllm        map[string]string `json:"vllm"`
	ExtraArgs   map[string]string `json:"extra_args"` // flag -> value; "true" writes the flag alone
	DefaultFlag string            `json:"default_flag"`
	Status      string            `json:"request_status"`
	DummyFPN    string            `json:"dummy_fpn"`
	YAML        string            `json:"yaml,omitempty"`
}

// ModelAddRequest is a client asking the admin to add a model: the model's own name (e.g. Qwen3-Embedding-8B)
// and the name their team wants to use for it. The admin finds the HF repo when adding it.
type ModelAddRequest struct {
	ID            string `json:"request_id"`
	Username      string `json:"uname"`
	ModelName     string `json:"model_name"`
	PreferredName string `json:"preferred_name"`
	Status        string `json:"status"` // PENDING | ADDED | REJECTED
}

type Data struct {
	Models         []Model           `json:"models"`
	DefaultConfigs []DefaultConfig   `json:"default_config"`
	GPUs           []GPU             `json:"gpu"`
	Variables      []Variable        `json:"variables"`
	Requests       []Request         `json:"model_request"`
	NextID         int               `json:"next_request_id"`
	AddRequests    []ModelAddRequest `json:"model_addition_request"`
	NextAddID      int               `json:"next_addition_id"`
}

func (d *Data) model(name string) *Model {
	for i := range d.Models {
		if d.Models[i].Name == name {
			return &d.Models[i]
		}
	}
	return nil
}

func (d *Data) defaultConfig(name string) *DefaultConfig {
	for i := range d.DefaultConfigs {
		if d.DefaultConfigs[i].ModelName == name {
			return &d.DefaultConfigs[i]
		}
	}
	return nil
}

func (d *Data) gpu(name string) *GPU {
	for i := range d.GPUs {
		if d.GPUs[i].Name == name {
			return &d.GPUs[i]
		}
	}
	return nil
}

func (d *Data) addRequest(id string) *ModelAddRequest {
	for i := range d.AddRequests {
		if d.AddRequests[i].ID == id {
			return &d.AddRequests[i]
		}
	}
	return nil
}

func (d *Data) request(id string) *Request {
	for i := range d.Requests {
		if d.Requests[i].ID == id {
			return &d.Requests[i]
		}
	}
	return nil
}

// store keeps every table in one JSON file.
// shortcut: whole-file rewrite under one lock; move to a DB (DB_Plan.md) before more than a handful of users.
type store struct {
	mu   sync.Mutex
	path string
	d    Data
}

func openStore(path string) (*store, error) {
	s := &store{path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.d = seed()
		return s, s.save()
	case err != nil:
		return nil, err
	}
	return s, json.Unmarshal(b, &s.d)
}

func (s *store) save() error {
	b, err := json.MarshalIndent(s.d, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path) // atomic: a crash never leaves half a file
}

// update runs f and saves; on error nothing is saved, but f must not leave d half-changed.
func (s *store) update(f func(d *Data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := f(&s.d); err != nil {
		return err
	}
	return s.save()
}

func (s *store) view(f func(d *Data)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.d)
}
