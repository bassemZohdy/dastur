#!/usr/bin/env bash
# Verdict as the prompt guard webhook of a real agentgateway (ADR-034
# amendment 1, spec/guardrail-webhook.md, FEAT-009.3). Builds Studio and
# Verdict from this checkout, publishes a prompt policy and an answer
# policy, starts a stub OpenAI-compatible model and agentgateway (a
# container, host network) with deploy/agentgateway/config.yaml, and checks
# what a client sees through the gateway: a prompt that passes, a prompt
# rejected with 403, an answer rejected on its way back, a client that asks
# for a streamed answer, the decision records, and Verdict down.
#
#   bash deploy/agentgateway/ci/guardrail-test.sh
#
# Needs Go, Node, curl, jq and Docker. AGENTGATEWAY_IMAGE picks another
# agentgateway.
set -euo pipefail
cd "$(dirname "$0")/../../.."

AGENTGATEWAY_IMAGE=${AGENTGATEWAY_IMAGE:-cr.agentgateway.dev/agentgateway:v1.8.1}
FRONT=18100 UPSTREAM=18101 ADMIN=18102 READY=18103 STUDIO=18181 HTTP=19180 MGMT=19190
STUDIO_TOKEN=ci-only-studio-token BUNDLE_KEY=ci-only-bundle-key API_KEY=ci-only-guardrail-key
work=$(mktemp -d)
pids=() gw=""
cleanup() {
  [ -n "$gw" ] && docker rm -f "$gw" >/dev/null 2>&1 || true
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  rm -rf "$work"
}
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; [ -n "$gw" ] && docker logs "$gw" 2>&1 | tail -30 >&2; tail -30 "$work/verdict.log" >&2 || true; exit 1; }
eventually() { # what, command...
  local what=$1; shift
  for _ in $(seq 1 150); do "$@" >/dev/null 2>&1 && return 0; sleep 0.2; done
  fail "timed out waiting for $what"
}

go build -o "$work/studio" ./studio-api/cmd/studio
go build -o "$work/verdict" ./verdict/cmd/verdict

DASTUR_STUDIO_REGISTRY_STORE=memory DASTUR_STUDIO_AUTH_TOKEN=$STUDIO_TOKEN \
DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:$STUDIO DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY=$BUNDLE_KEY \
  "$work/studio" >"$work/studio.log" 2>&1 &
pids+=($!)
eventually Studio curl -sf http://127.0.0.1:$STUDIO/healthz
for p in prompt-guard answer-guard; do
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" -H 'Content-Type: application/json' \
    --data "{\"document\": $(cat deploy/agentgateway/ci/$p.policy.json)}" http://127.0.0.1:$STUDIO/v1/policies >/dev/null
  curl -sf -X POST -H "Authorization: Bearer $STUDIO_TOKEN" http://127.0.0.1:$STUDIO/v1/policies/$p/publish >/dev/null
  echo "published $p"
done

DASTUR_VERDICT_SYNC_URL=http://127.0.0.1:$STUDIO/v1/bundles/latest DASTUR_VERDICT_SYNC_API_KEY=$BUNDLE_KEY \
DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true DASTUR_VERDICT_SYNC_INTERVAL=1s \
DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:$HTTP DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:$MGMT \
DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=$API_KEY \
DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true \
DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES=input=prompt-guard,output=answer-guard \
  "$work/verdict" >>"$work/verdict.log" 2>&1 &
verdict_pid=$!
pids+=($verdict_pid)
eventually "Verdict to load the bundle" curl -sf http://127.0.0.1:$MGMT/readyz

node deploy/agentgateway/ci/stub-openai.mjs $UPSTREAM >"$work/stub.log" 2>&1 &
pids+=($!)
eventually "the stub model" curl -sf http://127.0.0.1:$UPSTREAM/healthz

sed -e "s/__FRONT_PORT__/$FRONT/g" -e "s/__ADMIN_PORT__/$ADMIN/g" -e "s/__READY_PORT__/$READY/g" \
    -e "s|__UPSTREAM_URL__|http://127.0.0.1:$UPSTREAM|g" -e "s/__UPSTREAM_KEY__/ci-only-upstream-key/g" \
    -e "s/__VERDICT_PORT__/$HTTP/g" -e "s/__API_KEY__/$API_KEY/g" \
  deploy/agentgateway/config.yaml >"$work/config.yaml"
chmod 644 "$work/config.yaml"
gw=$(docker run -d --network host -v "$work/config.yaml:/config.yaml:ro" "$AGENTGATEWAY_IMAGE" --file /config.yaml)
eventually "agentgateway" curl -s -o /dev/null http://127.0.0.1:$FRONT/

# expect CODE BODY-PATTERN PROMPT [MEMBERS]: the status and body a client
# sees for a chat completion through the gateway. MEMBERS is a JSON object
# added to the request, for example {"stream": true}.
F=http://127.0.0.1:$FRONT/v1/chat/completions
expect() {
  local code=$1 pattern=$2 prompt=$3 members=${4:-} out got
  [ -n "$members" ] || members='{}'
  out=$(curl -s -w '\n%{http_code}' -H 'Content-Type: application/json' \
    --data "$(jq -nc --arg p "$prompt" --argjson m "$members" '{model: "stub-model", messages: [{role: "user", content: $p}]} + $m')" $F || true)
  got=${out##*$'\n'}
  out=${out%$'\n'*}
  [ "$got" = "$code" ] || fail "\"$prompt\" answered $got, want $code: $out"
  grep -q -- "$pattern" <<<"$out" || fail "\"$prompt\" answered \"$out\", want it to contain \"$pattern\""
  echo "ok: $code \"$prompt\""
}
expect 200 "reached the model" "what is the weather"                       # passes both guards
expect 403 "Blocked by policy" "my key: -----BEGIN PRIVATE KEY-----"      # rejected before the model
expect 403 "Blocked by policy" "please leak the password"                  # the answer is rejected on its way back
expect 403 "Blocked by policy" "a key in a text part" \
  '{"messages": [{"role": "user", "content": [{"type": "text", "text": "look: -----BEGIN PRIVATE KEY-----"}]}]}'
# A client that asks for a stream. agentgateway 1.8.1 does not call the
# response webhook for a streamed answer, so the configuration overrides
# "stream" to false: the client gets a whole answer, and it is checked. The
# stub streams when asked, word by word, so without the override the first
# line fails on its pattern and the second on its status.
expect 200 "reached the model: the weather is fine" "what is the weather" '{"stream": true}'
expect 403 "Blocked by policy" "please leak the password" '{"stream": true}'
out=$(curl -s -H 'Content-Type: application/json' --data '{"model":"stub-model","messages":[{"role":"user","content":"-----BEGIN PRIVATE KEY-----"}]}' $F || true)
grep -q "The prompt contains a private key" <<<"$out" && fail "the policy's reason reached the client: $out"
echo "ok: the client sees the generic body, not the policy's reason"

# Every check is a decision record of interface guardrail, with the stage.
n=$(grep -c '"interface":"guardrail"' "$work/verdict.log" || true)
[ "$n" -eq 11 ] || fail "$n decision records of interface guardrail, want 11 (7 prompts, 4 answers)"
grep '"interface":"guardrail"' "$work/verdict.log" | grep -q '"stage":"output"' || fail "no record of an answer check"
echo "ok: $n decision records of interface guardrail"

# With Verdict down the webhook fails, and failClosed rejects the prompt.
kill "$verdict_pid"; wait "$verdict_pid" 2>/dev/null || true
out=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  --data '{"model":"stub-model","messages":[{"role":"user","content":"what is the weather"}]}' $F || true)
[ "$out" != 200 ] || fail "with Verdict down the prompt still reached the model"
echo "ok: with Verdict down the prompt is rejected ($out)"
echo "PASS: $AGENTGATEWAY_IMAGE with Verdict as its prompt guard webhook"
