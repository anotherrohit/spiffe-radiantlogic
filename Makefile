# SPIFFE × RadiantLogic PoC — one-shot demo runner
.PHONY: help kind-up spire radiantlogic register apps demo teardown all \
        build-images push-images verify

CLUSTER_NAME ?= spiffe-rl-demo
KIND         ?= kind
KUBECTL      ?= kubectl
HELM         ?= helm

# Default: walk through the full demo
all: kind-up spire radiantlogic register apps demo

help:
	@echo "Targets:"
	@echo "  kind-up        Bring up a kind cluster"
	@echo "  spire          Deploy SPIRE server, agent, OIDC discovery"
	@echo "  radiantlogic   Deploy RadiantLogic + bootstrap token-exchange config"
	@echo "                 (set USE_KEYCLOAK=1 for the no-license fallback)"
	@echo "  register       Create SPIRE registration entries for caller + callee"
	@echo "  build-images   docker build the caller + callee images and load into kind"
	@echo "  apps           Deploy caller + callee workloads"
	@echo "  demo           Run the end-to-end token-exchange flow and print the trace"
	@echo "  verify         Sanity-check pods are healthy"
	@echo "  teardown       Tear down the kind cluster"

kind-up:
	./scripts/00-kind-up.sh $(CLUSTER_NAME)

spire:
	./scripts/01-deploy-spire.sh

radiantlogic:
	./scripts/02-deploy-radiantlogic.sh

register:
	./scripts/03-register-workloads.sh

build-images:
	docker build -t ghcr.io/example/spiffe-rl-caller:dev apps/caller
	docker build -t ghcr.io/example/spiffe-rl-callee:dev apps/callee
	$(KIND) load docker-image ghcr.io/example/spiffe-rl-caller:dev --name $(CLUSTER_NAME)
	$(KIND) load docker-image ghcr.io/example/spiffe-rl-callee:dev --name $(CLUSTER_NAME)

apps: build-images
	./scripts/04-deploy-apps.sh

demo:
	./scripts/05-run-demo.sh

verify:
	$(KUBECTL) -n spire get pods
	$(KUBECTL) -n radiantlogic get pods
	$(KUBECTL) -n apps get pods
	$(KUBECTL) -n spire exec spire-server-0 -c spire-server -- \
		/opt/spire/bin/spire-server entry show \
		-socketPath /tmp/spire-server/private/api.sock

teardown:
	./scripts/99-teardown.sh $(CLUSTER_NAME)
