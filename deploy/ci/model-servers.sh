#!/usr/bin/env bash
# FEAT-043: the openai and kserve model adapters against real model servers.
# Starts llama.cpp's server with a small GGUF instruct model (openai, the
# model is downloaded from its publisher and its sha256 is checked), and
# Seldon MLServer with a text classifier that is trained here, inside the
# server's own image (kserve). Waits until both are ready, runs the live
# tests of evaluators/model_servers_test.go, and removes its containers and
# its scratch directory on exit. No CI job runs this.
#
# Needs: docker, curl, sha256sum, go, and disk space: 0.5 GB for the model and
# about 15 GB for the MLServer image. Run from anywhere:
#   bash deploy/ci/model-servers.sh
#
# Optional environment:
#   DASTUR_MODELS_CACHE          where the model is kept (default ~/.cache/dastur-models)
#                                (this and TMPDIR must be paths the docker daemon can see)
#   DASTUR_MODELS_OPENAI_PORT    127.0.0.1 port of the llama.cpp server (default 18190)
#   DASTUR_MODELS_KSERVE_PORT    127.0.0.1 port of the MLServer (default 18192)
#   DASTUR_MODELS_MEMORY         memory limit of each server container (default 1536m)
#   DASTUR_MODELS_CPUS           CPU limit of each server container, a whole number (default 2)
set -euo pipefail

# Pins. A new model or server version is a change here, with its checksum.
LLAMA_IMAGE=ghcr.io/ggml-org/llama.cpp:server@sha256:39d531ef01cf30b251ab62fcab590bd8476e8a47f03f371ac6b0830859759365
MLSERVER_IMAGE=seldonio/mlserver:1.6.1@sha256:07890828601515d48c0fb73842aaf197cbcf245a5c855c789e890282b15ce390
MODEL_URL=https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf
MODEL_FILE=qwen2.5-0.5b-instruct-q4_k_m.gguf
MODEL_SHA256=74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db
# The pin of the openai model: llama.cpp answers with the name --alias gives it.
OPENAI_PIN=qwen2.5-0.5b-instruct-q4_k_m
KSERVE_MODEL=ticket-topic

cache=${DASTUR_MODELS_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/dastur-models}
openai_port=${DASTUR_MODELS_OPENAI_PORT:-18190}
kserve_port=${DASTUR_MODELS_KSERVE_PORT:-18192}
memory=${DASTUR_MODELS_MEMORY:-1536m}
cpus=${DASTUR_MODELS_CPUS:-2}

root=$(cd "$(dirname "$0")/../.." && pwd)
suffix=$$
openai_c=dastur-models-openai-$suffix
kserve_c=dastur-models-kserve-$suffix
work=$(mktemp -d)

cleanup() {
  docker rm -f "$openai_c" "$kserve_c" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

# fetch_model downloads the GGUF file once and checks its sha256 each time.
fetch_model() {
  mkdir -p "$cache"
  local file="$cache/$MODEL_FILE"
  if [ -f "$file" ] && echo "$MODEL_SHA256  $file" | sha256sum -c --status -; then
    return 0
  fi
  echo "downloading $MODEL_FILE from its publisher" >&2
  curl -fsSL --retry 3 -o "$file.part" "$MODEL_URL"
  if ! echo "$MODEL_SHA256  $file.part" | sha256sum -c --status -; then
    rm -f "$file.part"
    echo "the checksum of $MODEL_FILE does not match the pin" >&2
    return 1
  fi
  mv "$file.part" "$file"
}

# train_classifier writes the MLServer model directory: the settings and a
# scikit-learn pipeline trained by train.py inside the MLServer image.
train_classifier() {
  local dir="$work/kserve/$KSERVE_MODEL"
  mkdir -p "$dir"
  cat >"$dir/model-settings.json" <<JSON
{
  "name": "$KSERVE_MODEL",
  "implementation": "mlserver_sklearn.SKLearnModel",
  "parameters": {"version": "v1"}
}
JSON
  # The model is trained by a container run as this user, so the files
  # stay deletable. The script comes through stdin: a bind mount of the
  # checkout would not resolve when docker runs on a host of this shell.
  docker run --rm -i --network none --user "$(id -u):$(id -g)" -e HOME=/tmp \
    -v "$work/kserve:/work" --entrypoint python "$MLSERVER_IMAGE" \
    - "/work/$KSERVE_MODEL/model.joblib" <"$root/evaluators/testdata/model-servers/train.py"
  chmod -R a+rX "$work/kserve"
}

# wait_ready polls url until it answers 200, and fails when the container
# stops first, with its log.
wait_ready() { # name url container
  local name=$1 url=$2 c=$3
  for _ in $(seq 1 120); do
    if curl -sf -m 3 -o /dev/null "$url"; then
      return 0
    fi
    if [ "$(docker inspect -f '{{.State.Running}}' "$c" 2>/dev/null)" != true ]; then
      break
    fi
    sleep 2
  done
  echo "$name is not ready at $url" >&2
  docker logs "$c" >&2 || true
  return 1
}

fetch_model
train_classifier

docker run -d --name "$openai_c" --memory "$memory" --cpus "$cpus" \
  -p "127.0.0.1:$openai_port:8080" -v "$cache:/models:ro" "$LLAMA_IMAGE" \
  --host 0.0.0.0 --port 8080 -m "/models/$MODEL_FILE" --alias "$OPENAI_PIN" \
  -c 2048 --no-cache-prompt --threads "$cpus" >/dev/null
docker run -d --name "$kserve_c" --memory "$memory" --cpus "$cpus" \
  -p "127.0.0.1:$kserve_port:8080" -v "$work/kserve:/models:ro" \
  --entrypoint mlserver "$MLSERVER_IMAGE" start /models >/dev/null

wait_ready "the llama.cpp server" "http://127.0.0.1:$openai_port/health" "$openai_c"
wait_ready "the MLServer" "http://127.0.0.1:$kserve_port/v2/models/$KSERVE_MODEL/ready" "$kserve_c"

cd "$root"
if ! DASTUR_TEST_OPENAI_URL="http://127.0.0.1:$openai_port/v1" DASTUR_TEST_OPENAI_MODEL="$OPENAI_PIN" \
  DASTUR_TEST_KSERVE_URL="http://127.0.0.1:$kserve_port" DASTUR_TEST_KSERVE_MODEL="$KSERVE_MODEL" \
  go test -count=1 -v -run 'TestLive(OpenAI|KServe)$' ./evaluators/; then
  docker logs --tail 20 "$openai_c" >&2 || true
  docker logs --tail 20 "$kserve_c" >&2 || true
  exit 1
fi
