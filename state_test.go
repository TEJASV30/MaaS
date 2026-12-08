package main

import "testing"

func TestLifecycle(t *testing.T) {
	path := []struct {
		to  string
		who role
	}{
		{"FPN_IN_REVIEW", admin}, {"FPN_APPROVED", admin}, {"GPU_PROCURED", admin}, {"YAML_READY", platform},
		{"DEPLOYING", admin}, {"LOAD_TESTING", platform}, {"LIVE", platform}, {"DELETE_REQUESTED", client},
		{"DELETE_APPROVED", admin}, {"GATEWAY_REMOVED", platform}, {"GITOPS_CLEANED", platform},
		{"K8S_DELETED", platform}, {"GPU_DISPOSED", platform}, {"DELETED", platform},
	}
	from, pre := "SUBMITTED", ""
	for _, s := range path {
		b := moveBody{To: s.to, Reason: "r", FPNRef: "T-1", GPUDisposition: "RETURN_TO_POOL"}
		if err := checkMove(from, b, pre, s.who); err != nil {
			t.Fatalf("%s -> %s: %v", from, s.to, err)
		}
		if s.to == "DELETE_REQUESTED" {
			pre = from
		}
		from = s.to
	}

	denied := []struct {
		name, from, to, pre string
		who                 role
	}{
		{"skip FPN review", "SUBMITTED", "FPN_APPROVED", "", admin},
		{"client cancels after FPN approval", "FPN_APPROVED", "CANCELLED", "", client},
		{"client force-deletes", "LIVE", "DELETE_APPROVED", "", client},
		{"withdraw to wrong status", "DELETE_REQUESTED", "LIVE", "DEPLOY_FAILED", client},
		{"revive deleted", "DELETED", "LIVE", "", admin},
	}
	for _, d := range denied {
		if checkMove(d.from, moveBody{To: d.to, Reason: "r"}, d.pre, d.who) == nil {
			t.Errorf("%s: allowed", d.name)
		}
	}
	if checkMove("FPN_IN_REVIEW", moveBody{To: "REJECTED"}, "", admin) == nil {
		t.Error("reject without reason: allowed")
	}
	if checkMove("LIVE", moveBody{To: "DELETE_APPROVED", GPUDisposition: "RETURN_TO_POOL"}, "", admin) == nil {
		t.Error("force delete without reason: allowed")
	}
}
