#!/usr/bin/env bash
# Drives the end-to-end demo: triggers the caller's /call endpoint and
# pretty-prints the resulting trace, plus tails the callee's logs to show
# the validated token claims.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

CALLER_POD=$(kubectl -n apps get pod -l app=caller -o jsonpath='{.items[0].metadata.name}')
CALLEE_POD=$(kubectl -n apps get pod -l app=callee -o jsonpath='{.items[0].metadata.name}')

if [[ -z "$CALLER_POD" || -z "$CALLEE_POD" ]]; then
  echo "ERROR: caller or callee pod not found in 'apps' namespace" >&2
  exit 1
fi

echo "==> Caller: $CALLER_POD"
echo "==> Callee: $CALLEE_POD"
echo

echo "==> Tailing callee logs in background"
kubectl -n apps logs -f "$CALLEE_POD" --tail=10 &
LOG_PID=$!
trap "kill $LOG_PID 2>/dev/null || true" EXIT

sleep 1

echo
echo "==> Triggering token-exchange flow via caller's /call endpoint"
echo

# Use kubectl port-forward + curl, or exec into a temporary curl pod.
# Simplest: exec curl into the caller pod itself if curl is available, else
# port-forward. The distroless caller image has no shell, so we port-forward.
kubectl -n apps port-forward "$CALLER_POD" 18080:8080 >/tmp/pf.log 2>&1 &
PF_PID=$!
trap "kill $LOG_PID $PF_PID 2>/dev/null || true" EXIT

# Wait for port-forward
for i in {1..20}; do
  if curl -sf http://localhost:18080/healthz >/dev/null 2>&1; then break; fi
  sleep 0.5
done

echo
echo "─── Flow trace ────────────────────────────────────────────────────────"
curl -sS http://localhost:18080/call | tee /tmp/demo-trace.json
echo
echo "──────────────────────────────────────────────────────────────────────"
echo
echo "Full trace saved to /tmp/demo-trace.json"
echo
sleep 2
