#!/usr/bin/env bash
# Creates SPIRE registration entries for the caller and callee workloads.
# Idempotent — safe to re-run.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

echo "==> Applying registration Job"
kubectl apply -f manifests/workloads/03-spire-registration-job.yaml

echo "==> Waiting for Job to complete..."
kubectl -n spire wait --for=condition=complete \
  --timeout=180s job/register-workloads

echo "==> Registration entries:"
kubectl -n spire exec spire-server-0 -c spire-server -- \
  /opt/spire/bin/spire-server entry show \
  -socketPath /tmp/spire-server/private/api.sock
