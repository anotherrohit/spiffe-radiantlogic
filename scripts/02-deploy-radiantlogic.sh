#!/usr/bin/env bash
# Deploys RadiantLogic IDM via Helm and runs the bootstrap Job that wires up
# the SPIRE-as-IdP federation + token-exchange policy.
#
# Setting USE_KEYCLOAK=1 swaps in the Keycloak fallback so you can validate
# the architecture without an RL license.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if [[ "${USE_KEYCLOAK:-0}" == "1" ]]; then
  echo "==> USE_KEYCLOAK=1: deploying Keycloak as the OIDC provider"
  helm repo add bitnami https://charts.bitnami.com/bitnami >/dev/null 2>&1 || true
  helm repo update bitnami >/dev/null
  helm upgrade --install radiantlogic bitnami/keycloak \
    --namespace radiantlogic \
    --set auth.adminUser=admin \
    --set auth.adminPassword=admin \
    --set service.type=ClusterIP
  kubectl -n radiantlogic rollout status statefulset/radiantlogic --timeout=240s

  echo "==> Configuring Keycloak realm (token-exchange + SPIRE federation)..."
  echo "    NOTE: token-exchange in Keycloak requires --features=token-exchange,admin-fine-grained-authz"
  echo "    See manifests/radiantlogic/README.md for the realm import file."
  exit 0
fi

echo "==> Deploying RadiantLogic IDM via Helm"
echo "    (Requires registry credentials + license. See manifests/radiantlogic/README.md)"

# Pre-flight: license + registry secret must exist
for secret in radiantlogic-license radiantlogic-registry radiantlogic-admin-creds; do
  if ! kubectl -n radiantlogic get secret "$secret" >/dev/null 2>&1; then
    cat <<EOF
ERROR: Secret 'radiantlogic/$secret' does not exist.

Create it before continuing. See manifests/radiantlogic/README.md.

  kubectl create secret generic $secret --namespace radiantlogic ...

Skipping RL deployment. Re-run after creating the secret(s),
or run with USE_KEYCLOAK=1 for the no-license fallback.
EOF
    exit 1
  fi
done

helm repo add radiantlogic https://repo.radiantlogic.com/helm >/dev/null 2>&1 || true
helm repo update radiantlogic >/dev/null
helm upgrade --install radiantlogic radiantlogic/idm \
  --namespace radiantlogic \
  --values manifests/radiantlogic/01-radiantlogic-values.yaml

echo "==> Waiting for RadiantLogic to come up..."
kubectl -n radiantlogic rollout status deployment/radiantlogic --timeout=300s

echo "==> Applying token-exchange config + bootstrap Job"
kubectl apply -f manifests/radiantlogic/02-token-exchange-config.yaml

echo "==> Waiting for bootstrap Job to finish..."
kubectl -n radiantlogic wait --for=condition=complete \
  --timeout=180s job/radiantlogic-bootstrap

echo "==> RadiantLogic deployed and configured."
kubectl -n radiantlogic get pods
