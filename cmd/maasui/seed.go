package main

import "strings"

// seed is the first run's data, taken from the bank's current values files: each model's default config is
// its file minus nodeSelector, tolerations, resources and vllm (from the GPU and the request) and the
// deployment names servedName and fullnameOverride (from the request).
func seed() Data {
	tolerations := `tolerations:
  - key: "nvidia.com/gpu"
    operator: "Exists"
    effect: "NoSchedule"`
	var models []Model
	// Models are named after their HF repo, as hf_fetch_scan.sh names folders; lea-, ai-banking- etc. are deployment names.
	dc := func(repo, meta string) DefaultConfig {
		name := strings.ReplaceAll(repo, "/", "__")
		models = append(models, Model{Name: name, Status: "AVAILABLE", HFRepo: repo, Revision: "main"}) // already running in UAT
		return DefaultConfig{ModelName: name, Metadata: meta}
	}
	d := Data{
		GPUs: []GPU{
			{Name: "L4", Nodepool: "gpu-l4-vllm-bge-m3", Metadata: tolerations},
			{Name: "RTX-PRO-6000", Nodepool: "rtx-6000-node-pool", MaxMemory: "64Gi", MaxCPU: "32", Metadata: tolerations},
			{Name: "RTX-PRO-6000-FLEX", Nodepool: "rtx-6000-node-qwen", MaxMemory: "64Gi", MaxCPU: "32",
				Metadata: `  cloud.google.com/gke-flex-start: "true"`},
		},
		DefaultConfigs: []DefaultConfig{
			dc("Qwen/Qwen3-Reranker-4B", `namespace: litellm-uat

model:
  path: Qwen__Qwen3-Reranker-4B`),
			dc("Qwen/Qwen3.8-27B-FP8", `namespace: litellm-uat

model:
  path: Qwen__Qwen3.8-27B-FP8/Qwen__Qwen3.8-27B-FP8

probes:
  readiness:
    initialDelaySeconds: 600
  liveness:
    initialDelaySeconds: 600`),
			dc("Qwen/Qwen3.6-35B-A3B", `replicaCount: 1
namespace: litellm-uat
image:
  registry: asia-south1-docker.pkg.dev/hbl-dev-gcp-gen-ai-prj-spk-5a
  repository: genai-docker-dio-virtual-repo/vllm
  name: vllm-openai
  tag: v0.33.0
  pullPolicy: IfNotPresent

model:
  # Model directory name inside the common GCS model registry bucket.
  path: Qwen--Qwen3.6-35B-A3B

modelRegistry:
  bucket: gs://models_registry

initContainer:
  image: docker.io/google/cloud-sdk@sha256:ba0ff67690bbd11c4af8f81823ec464c9a6c80f8538effa2952c273f0dd4f16a

serviceAccount:
  name: ksa-genai

monitoring:
  enabled: true
  port: http
  path: /metrics
  interval: 30s
  timeout: 15s

probes:
  readiness:
    periodSeconds: 20
    timeoutSeconds: 10
    failureThreshold: 4
  liveness:
    periodSeconds: 60
    timeoutSeconds: 10800
    failureThreshold: 4

  startupProbe:
    periodSeconds: 10
    timeoutSeconds: 5
    failureThreshold: 90

deployment:
  minReadySeconds: 160
  progressDeadlineSeconds: 1200
  revisionHistoryLimit: 10
  terminationGracePeriodSeconds: 30

strategy:
  type: RollingUpdate
  rollingUpdate:
    maxSurge: 1
    maxUnavailable: 1

storage:
  model:
    type: emptyDir
  dshm:
    medium: Memory

service:
  enabled: true
  type: ClusterIP
  port: 8080`),
			dc("google/gemma-4-31B-it", `namespace: litellm-uat

model:
  path: gemma-4-31B-it

probes:
  readiness:
    initialDelaySeconds: 0`),
			dc("BAAI/bge-reranker-v2-m3", `namespace: litellm-uat

model:
  path: bge-reranker-v2-m3`),
			dc("BAAI/bge-m3", `namespace: litellm-uat

model:
  path: bge-m3

modelRegistry:
  bucket: gs://embeddings-model/huggingface  # Custom GCS override`),
		},
		NextID: 1,
	}
	d.Models = models
	// The vllm keys and extraArgs flags the bank's files use. Host, port and rootPath are platform settings, so clients start without them.
	for _, v := range []string{"host", "port", "rootPath", "maxModelLen", "maxNumSeqs", "maxNumBatchedTokens", "gpuMemoryUtilization",
		"enableExpertParallel", "enablePrefixCaching", "enableAutoToolChoice", "enableChunkedPrefill", "toolCallParser", "reasoningParser"} {
		d.Variables = append(d.Variables, Variable{Name: v, Kind: "vllm", Open: v != "host" && v != "port" && v != "rootPath"})
	}
	for _, f := range []string{"--dtype", "--runner", "--hf-overrides", "--chat-template", "--reasoning-parser", "--limit-mm-per-prompt",
		"--kv-cache-dtype", "--tensor-parallel-size", "--speculative-config", "--max-num-queued-reqs", "--max-num-queued-tokens"} {
		d.Variables = append(d.Variables, Variable{Name: f, Kind: "extraArg", Open: true})
	}
	return d
}
