#!/usr/bin/env bash
# Tears down the kind cluster.
set -euo pipefail
CLUSTER="${1:-spiffe-rl-demo}"
kind delete cluster --name "$CLUSTER"
