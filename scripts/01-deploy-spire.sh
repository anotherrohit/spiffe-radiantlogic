#!/usr/bin/env bash
# Deploys SPIRE server (StatefulSet), agent (DaemonSet), the SPIFFE CSI
# driver, and the OIDC Discovery Provider sidecar.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

echo "==> Creating namespaces"
kubectl apply -f manifests/00-namespaces.yaml

echo "==> Installing SPIFFE CSI driver (Helm)"
helm repo add spiffe https://spiffe.github.io/helm-charts-hardened/ >/dev/null 2>&1 || true
helm repo update spiffe >/dev/null
helm upgrade --install spiffe-csi-driver spiffe/spiffe-csi-driver \
  --namespace spire \
  --set "agentSocketPath=/run/spire/agent-sockets/spire-agent.sock"

echo "==> Applying SPIRE server manifests"
kubectl apply -f manifests/spire/01-server-rbac.yaml
kubectl apply -f manifests/spire/05-bundle-configmap.yaml
kubectl apply -f manifests/spire/02-server-config.yaml
kubectl apply -f manifests/spire/10-oidc-discovery-provider.yaml
kubectl apply -f manifests/spire/04-server-service.yaml
kubectl apply -f manifests/spire/03-server-statefulset.yaml

echo "==> Waiting for SPIRE server pod to be ready..."
kubectl -n spire rollout status statefulset/spire-server --timeout=180s

echo "==> Applying SPIRE agent manifests"
kubectl apply -f manifests/spire/06-agent-rbac.yaml
kubectl apply -f manifests/spire/07-agent-config.yaml
kubectl apply -f manifests/spire/08-agent-daemonset.yaml

echo "==> Waiting for SPIRE agent DaemonSet..."
kubectl -n spire rollout status daemonset/spire-agent --timeout=180s

echo "==> SPIRE deployed. Server pod and OIDC discovery sidecar:"
kubectl -n spire get pods -o wide
