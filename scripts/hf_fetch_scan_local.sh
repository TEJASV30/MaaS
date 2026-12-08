#!/bin/bash
# Local (macOS/Docker) copy of the jump VM's /models/hf_fetch_scan.sh: same steps and output lines,
# but docker instead of podman, the public Docker Hub garuda image, and models under $MAAS_MODELS.
# Usage: hf_fetch_scan_local.sh <repo-id> [tag|branch|commit]
set -euo pipefail

GARUDA_IMAGE="${GARUDA_IMAGE:-mishrarajat91/garuda:latest}"
BASE="${MAAS_MODELS:-$HOME/maas-models}"
REPO_ID="${1:-}"
REVISION="${2:-main}"

if [[ -z "$REPO_ID" ]]; then
  echo "Usage: $0 <repo-id> [tag|branch|commit]"
  exit 1
fi

AUTH=()
[[ -n "${HF_TOKEN:-}" ]] && AUTH=(-H "Authorization: Bearer $HF_TOKEN")

# Resolve tag/branch to an exact commit (the ${AUTH[@]+...} form keeps macOS bash 3.2 happy with an empty array)
SHA=$(curl -sf ${AUTH[@]+"${AUTH[@]}"} "https://huggingface.co/api/models/${REPO_ID}/revision/${REVISION}" \
      | python3 -c 'import sys,json;print(json.load(sys.stdin)["sha"])') \
  || { echo "ERROR: revision '$REVISION' not found for $REPO_ID"; exit 1; }
SHORT=${SHA:0:7}

NAME="${REPO_ID//\//__}"
STAMP=$(date +%Y%m%d-%H%M%S)
MODEL_DIR="$BASE/hf/$NAME/${REVISION}@${SHORT}"
SCAN_DIR="$BASE/scans/$NAME/${REVISION}@${SHORT}/$STAMP"
LOG="$BASE/logs/${NAME}_$STAMP.log"
mkdir -p "$MODEL_DIR" "$SCAN_DIR" "$BASE/logs"

exec > >(tee -a "$LOG") 2>&1
echo "Repo     : $REPO_ID"
echo "Revision : $REVISION -> $SHA"
echo "Model    : $MODEL_DIR"
echo "Scan out : $SCAN_DIR"

if [[ ! -f "$MODEL_DIR/DOWNLOAD_INFO.txt" ]]; then
  hf download "$REPO_ID" --revision "$SHA" --local-dir "$MODEL_DIR"
  cat > "$MODEL_DIR/DOWNLOAD_INFO.txt" <<INFO
repo_id=$REPO_ID
requested_revision=$REVISION
commit_sha=$SHA
downloaded_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
INFO
else
  echo "Already downloaded, skipping."
fi

# Scan: model read-only, output in a separate folder
docker run --rm \
  -v "${MODEL_DIR}:/model:ro" \
  -v "${SCAN_DIR}:/out" \
  "$GARUDA_IMAGE" all \
  --local-path /model --repo-id "$REPO_ID" --out /out

echo "HTML  : $SCAN_DIR/reports/scan_report.html"
echo "SARIF : $SCAN_DIR/reports/scan_results.sarif"
echo "Log   : $LOG"
