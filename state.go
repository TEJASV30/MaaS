package main

import (
	"fmt"
	"slices"
)

type role string

const (
	admin    role = "admin"
	client   role = "client"
	platform role = "platform"
)

type move struct{ from, to string }

// Every allowed status change and who may make it (PRD §2 diagrams, §3-4 stories).
// Teardown status is the last step that finished, so a failed step is retried by re-running the next one.
var moves = map[move][]role{
	{"SUBMITTED", "FPN_IN_REVIEW"}:    {admin},
	{"SUBMITTED", "CANCELLED"}:        {client},
	{"FPN_IN_REVIEW", "CANCELLED"}:    {client},
	{"FPN_IN_REVIEW", "FPN_APPROVED"}: {admin},
	{"FPN_IN_REVIEW", "REJECTED"}:     {admin},
	{"FPN_APPROVED", "GPU_PROCURED"}:  {admin},
	{"GPU_PROCURED", "YAML_READY"}:    {platform},
	{"YAML_READY", "DEPLOYING"}:       {admin},
	{"DEPLOYING", "LOAD_TESTING"}:     {platform},
	{"DEPLOYING", "DEPLOY_FAILED"}:    {platform},
	{"DEPLOY_FAILED", "DEPLOYING"}:    {admin},
	{"LOAD_TESTING", "LIVE"}:          {platform},
	{"LOAD_TESTING", "LOAD_TEST_FAILED"}: {platform},
	{"LOAD_TEST_FAILED", "DEPLOYING"}: {admin},

	{"LIVE", "DELETE_REQUESTED"}:          {client},
	{"DEPLOY_FAILED", "DELETE_REQUESTED"}: {client},
	{"DELETE_REQUESTED", "LIVE"}:          {client, admin}, // client withdraws or admin rejects
	{"DELETE_REQUESTED", "DEPLOY_FAILED"}: {client, admin},
	{"DELETE_REQUESTED", "DELETE_APPROVED"}: {admin},
	{"LIVE", "DELETE_APPROVED"}:             {admin}, // Force Delete
	{"DEPLOY_FAILED", "DELETE_APPROVED"}:    {admin},
	{"LOAD_TEST_FAILED", "DELETE_APPROVED"}: {admin},
	{"DELETE_APPROVED", "GATEWAY_REMOVED"}:  {platform},
	{"GATEWAY_REMOVED", "GITOPS_CLEANED"}:   {platform},
	{"GITOPS_CLEANED", "K8S_DELETED"}:       {platform},
	{"K8S_DELETED", "GPU_DISPOSED"}:         {platform},
	{"GPU_DISPOSED", "DELETED"}:             {platform},
}

type moveBody struct {
	To             string `json:"to"`
	Reason         string `json:"reason,omitempty"`
	FPNRef         string `json:"fpn_ref,omitempty"`
	GPUDisposition string `json:"gpu_disposition,omitempty"`
}

// checkMove says whether `who` may move a request from `from` as b asks.
// preDelete is the status the request had before DELETE_REQUESTED.
func checkMove(from string, b moveBody, preDelete string, who role) error {
	if !slices.Contains(moves[move{from, b.To}], who) {
		return httpErr{409, fmt.Sprintf("%s cannot move a request from %s to %s", who, from, b.To)}
	}
	if from == "DELETE_REQUESTED" && b.To != "DELETE_APPROVED" && b.To != preDelete {
		return httpErr{409, "a withdrawn or rejected delete returns the request to " + preDelete}
	}
	reasonNeeded := b.To == "REJECTED" || b.To == "DELETE_REQUESTED" ||
		(b.To == "DELETE_APPROVED" && from != "DELETE_REQUESTED") || // Force Delete
		(from == "DELETE_REQUESTED" && who == admin && b.To != "DELETE_APPROVED") // delete rejected
	switch {
	case reasonNeeded && b.Reason == "":
		return bad("a reason is required")
	case b.To == "FPN_APPROVED" && b.FPNRef == "":
		return bad("fpn_ref is required")
	case b.To == "DELETE_APPROVED" && b.GPUDisposition != "RELEASE_TO_CLOUD" && b.GPUDisposition != "RETURN_TO_POOL":
		return bad("gpu_disposition must be RELEASE_TO_CLOUD or RETURN_TO_POOL")
	}
	return nil
}
