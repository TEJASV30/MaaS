package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	topKeyRe = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_-]*):`)
	modelRe  = regexp.MustCompile(`(?m)^model:[ \t]*(#.*)?$`)
	served   = regexp.MustCompile(`(?m)^\s+servedName:`)
	dnsRe    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,51}[a-z0-9])?$`) // Helm release names: DNS label, room for suffixes
	plainRe  = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)                   // safe as a bare YAML scalar: numbers, true, /UAT/vllm, qwen3_coder
	memRe    = regexp.MustCompile(`^(\d+)(Mi|Gi)$`)
)

// generated are the keys the portal writes itself, so a default config or GPU metadata may not set them.
var generated = map[string]bool{"nodeSelector": true, "resources": true, "vllm": true}

func checkYAMLBlock(what, y string, alsoForbidden ...string) error {
	if strings.Contains(y, "\t") {
		return fmt.Errorf("%s: YAML may not contain tabs", what)
	}
	for _, m := range topKeyRe.FindAllStringSubmatch(y, -1) {
		if generated[m[1]] || contains(alsoForbidden, m[1]) {
			return fmt.Errorf("%s may not set %s; the portal writes it from the GPU and the request", what, m[1])
		}
	}
	return nil
}

// checkDefaultConfig: a model's defaults may not set what comes from the GPU or the request.
func checkDefaultConfig(y string) error {
	if served.MatchString(y) {
		return fmt.Errorf("default config may not set servedName; each request sets it")
	}
	return checkYAMLBlock("default config", y, "tolerations", "fullnameOverride")
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// scalar writes a value as typed when it's a plain word or number, or already a quoted string; otherwise quotes it.
func scalar(v string) string {
	if plainRe.MatchString(v) {
		return v
	}
	var s string
	if strings.HasPrefix(v, `"`) && json.Unmarshal([]byte(v), &s) == nil {
		return v
	}
	return strconv.Quote(v)
}

// arg quotes an extraArgs item in the house style: double quotes, or single quotes when it holds JSON.
func arg(a string) string {
	if strings.Contains(a, `"`) {
		return "'" + strings.ReplaceAll(a, "'", "''") + "'"
	}
	return strconv.Quote(a)
}

func memMi(s string) (int, bool) {
	m := memRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	if m[2] == "Gi" {
		n *= 1024
	}
	return n, true
}

// renderYAML builds the values file: the model's default config, then the GPU's node placement, then the request.
func renderYAML(r Request, dc DefaultConfig, g GPU, vars []Variable) string {
	var b strings.Builder
	meta := strings.TrimSpace(dc.Metadata)
	if r.Fullname != "" {
		meta = "fullnameOverride: " + r.Fullname + "\n" + meta
	}
	if loc := modelRe.FindStringIndex(meta); loc != nil { // servedName goes inside the model: block
		meta = meta[:loc[1]] + "\n  servedName: " + scalar(r.ServedName) + meta[loc[1]:]
	} else {
		meta += "\n\nmodel:\n  servedName: " + scalar(r.ServedName)
	}
	b.WriteString(meta)
	b.WriteString("\n\nnodeSelector:\n  cloud.google.com/gke-nodepool: " + scalar(g.Nodepool) + "\n")
	if m := strings.TrimRight(g.Metadata, "\n "); m != "" {
		if !strings.HasPrefix(m, "  ") {
			b.WriteString("\n") // a new top-level key, not more nodeSelector entries
		}
		b.WriteString(m + "\n")
	}
	n := strconv.Quote(r.GPUCount)
	b.WriteString("\nresources:\n  limits:\n    nvidia.com/gpu: " + n + "\n  requests:\n    nvidia.com/gpu: " + n + "\n")
	if r.Memory != "" {
		b.WriteString("    memory: " + r.Memory + "\n")
	}
	if r.CPU != "" {
		b.WriteString("    cpu: " + strconv.Quote(r.CPU) + "\n")
	}
	var vl, ea []string
	for _, v := range vars {
		switch val := r.Vllm[v.Name]; {
		case v.Kind == "vllm" && val != "":
			vl = append(vl, "  "+v.Name+": "+scalar(val))
		case v.Kind == "extraArg" && r.ExtraArgs[v.Name] == "true":
			ea = append(ea, "    - "+arg(v.Name)) // on/off flag, e.g. --enable-prompt-tokens-details
		case v.Kind == "extraArg" && r.ExtraArgs[v.Name] != "":
			ea = append(ea, "    - "+arg(v.Name), "    - "+arg(r.ExtraArgs[v.Name]))
		}
	}
	if len(ea) > 0 {
		vl = append(vl, append([]string{"  extraArgs:"}, ea...)...)
	}
	if len(vl) > 0 {
		b.WriteString("\nvllm:\n" + strings.Join(vl, "\n") + "\n")
	}
	return b.String()
}

// validateRequest checks a request against the tables. Fields are free text, so this is where bad input stops.
func validateRequest(d *Data, r Request) error {
	if strings.TrimSpace(r.UseCase) == "" {
		return fmt.Errorf("use case name is required")
	}
	if !plainRe.MatchString(r.ServedName) {
		return fmt.Errorf("servedName is required: letters, digits and - _ . / only, e.g. lea-qwen3-35b-a3b")
	}
	if r.Fullname != "" && !dnsRe.MatchString(r.Fullname) {
		return fmt.Errorf("fullnameOverride must be lowercase letters, digits and -, up to 53 characters")
	}
	if m := d.model(r.Model); m == nil || m.Status != "AVAILABLE" {
		return fmt.Errorf("model %q is not available; use a name from the list on this page", r.Model)
	}
	if err := validateGPU(d, r); err != nil {
		return err
	}
	for _, m := range []map[string]string{r.Vllm, r.ExtraArgs} {
		for k, v := range m {
			if strings.ContainsAny(v, "\n\r") {
				return fmt.Errorf("%s must be one line", k)
			}
		}
	}
	return nil
}

// validateGPU checks the GPU page: the GPU exists and the request fits its limits.
func validateGPU(d *Data, r Request) error {
	g := d.gpu(r.GPU)
	if g == nil {
		return fmt.Errorf("GPU %q doesn't exist; see the GPU list on this page", r.GPU)
	}
	if n, err := strconv.Atoi(r.GPUCount); err != nil || n < 1 || n > 8 {
		return fmt.Errorf("GPU count must be a whole number from 1 to 8")
	}
	if r.Memory != "" {
		mi, ok := memMi(r.Memory)
		if !ok {
			return fmt.Errorf("memory must look like 64Gi or 512Mi")
		}
		if max, ok := memMi(g.MaxMemory); ok && mi > max {
			return fmt.Errorf("memory %s is above the %s allowed on %s", r.Memory, g.MaxMemory, g.Name)
		}
	}
	if r.CPU != "" {
		c, err := strconv.Atoi(r.CPU)
		if err != nil || c < 1 {
			return fmt.Errorf("cpu must be a whole number")
		}
		if max, err := strconv.Atoi(g.MaxCPU); err == nil && c > max {
			return fmt.Errorf("cpu %d is above the %d allowed on %s", c, max, g.Name)
		}
	}
	return nil
}
