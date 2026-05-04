#!/usr/bin/env bash
# Deploys the caller + callee workloads. Assumes images have been built and
# loaded into the cluster (see `make build-images`).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

kubectl apply -f manifests/workloads/01-caller.yaml
kubectl apply -f manifests/workloads/02-callee.yaml

echo "==> Waiting for caller + callee to be ready..."
kubectl -n apps rollout status deployment/caller --timeout=120s
kubectl -n apps rollout status deployment/callee --timeout=120s

echo "==> Workloads ready:"
kubectl -n apps get pods -o wide
