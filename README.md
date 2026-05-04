# SPIFFE × RadiantLogic — Workload Identity Token Exchange PoC

A runnable Kubernetes proof-of-concept that integrates **SPIRE** (the SPIFFE
runtime) with **RadiantLogic IDM** as an OIDC provider, demonstrating a
production-shape **OAuth 2.0 Token Exchange (RFC 8693)** flow:

> A workload proves *what it is* with a SPIRE-issued **JWT-SVID**, exchanges
> that SVID at RadiantLogic's `/token` endpoint for a RadiantLogic-issued
> **access token**, and uses it to call a downstream service that only trusts
> RadiantLogic.

This bridges the SPIFFE world (machine identity, short-lived, attestation-based)
with the OIDC/OAuth world (human-grade access tokens, scopes, fine-grained
authorization policy in RL).

---

## Architecture

```
┌──────────────────────────── Kubernetes Cluster ─────────────────────────────┐
│                                                                              │
│  ns: spire                                ns: radiantlogic                   │
│  ┌────────────────────┐                   ┌──────────────────────────────┐  │
│  │  SPIRE Server      │                   │  RadiantLogic IDM            │  │
│  │  (StatefulSet)     │                   │  - OIDC discovery            │  │
│  │  trust domain:     │                   │  - JWKS                      │  │
│  │  example.org       │                   │  - /token  (RFC 8693)        │  │
│  └─────────┬──────────┘                   │  - admin console             │  │
│            │                              └──────────────┬───────────────┘  │
│  ┌─────────▼──────────┐                                  │                  │
│  │  SPIRE Agent       │                                  │ trusts via JWKS │
│  │  (DaemonSet)       │                                  │                  │
│  └─────────┬──────────┘                                  │                  │
│            │                                              │                  │
│  ┌─────────▼──────────┐  ──── JWKS (federation) ─────────┘                  │
│  │  SPIRE OIDC        │                                                     │
│  │  Discovery         │                                                     │
│  │  Provider          │                                                     │
│  └────────────────────┘                                                     │
│                                                                              │
│  ns: apps                                                                    │
│  ┌────────────────┐                                ┌────────────────┐       │
│  │  caller        │ ─── Authorization: Bearer ───► │  callee        │       │
│  │  (Go)          │     (RL access_token)          │  (Go)          │       │
│  │                │                                │                │       │
│  │  Workload API  │                                │  validates via │       │
│  │  via CSI mount │                                │  RL JWKS       │       │
│  └────────────────┘                                └────────────────┘       │
└──────────────────────────────────────────────────────────────────────────────┘
```

### Sequence — what happens on every call

```
caller                  SPIRE Agent           RadiantLogic         callee
  │                          │                      │                 │
  │ 1. FetchJWTSVID          │                      │                 │
  │   audience=radiantlogic ►│                      │                 │
  │                          │                      │                 │
  │ ◄── JWT-SVID (5 min) ────│                      │                 │
  │                                                 │                 │
  │ 2. POST /token  (RFC 8693)                      │                 │
  │    grant_type=token-exchange                    │                 │
  │    subject_token=<JWT-SVID>                     │                 │
  │    subject_token_type=...:jwt                   │                 │
  │    audience=spiffe://example.org/ns/apps/sa/callee               │
  │ ──────────────────────────────────────────────►│                 │
  │                                                 │                 │
  │                          (RL validates SVID ────┤                 │
  │                           against SPIRE JWKS)   │                 │
  │                                                 │                 │
  │ ◄── access_token (RL-signed JWT) ───────────────│                 │
  │                                                                   │
  │ 3. GET /protected                                                 │
  │    Authorization: Bearer <RL access_token>                        │
  │ ─────────────────────────────────────────────────────────────────►│
  │                                                                   │
  │                                          (callee validates ──────┤
  │                                           via RL JWKS)            │
  │ ◄── 200 {claims, who-am-i} ───────────────────────────────────────│
```

---

## Why this shape?

| Concern | Solution in this PoC |
|---|---|
| Workloads need **attested** identity | SPIRE issues SVIDs only after k8s_psat node attestation + workload selectors |
| Existing services speak **OIDC**, not SPIFFE | Token exchange at RL converts SVID → standard OIDC access token |
| **Short-lived** credentials everywhere | SVIDs (5 min default) and RL access tokens (configurable, e.g. 5 min) |
| Centralized **policy** for who can call what | RL evaluates token exchange request — applies its policy engine |
| Audit trail | RL logs every token exchange with the originating SPIFFE ID |
| No long-lived secrets in workloads | Workloads have **no** static client_id/secret — identity is the SVID |

---

## Repository layout

```
spiffe-radiantlogic-poc/
├── README.md                       ← you are here
├── ARCHITECTURE.md                 ← deeper sequence + threat model
├── Makefile                        ← one-command demo
├── apps/
│   ├── caller/                     ← Go: SVID → token-exchange → call callee
│   │   ├── Dockerfile
│   │   ├── go.mod
│   │   └── main.go
│   └── callee/                     ← Go: validates RL access tokens
│       ├── Dockerfile
│       ├── go.mod
│       └── main.go
├── manifests/
│   ├── 00-namespaces.yaml
│   ├── spire/                      ← SPIRE server, agent, OIDC discovery
│   │   ├── 01-server-rbac.yaml
│   │   ├── 02-server-config.yaml
│   │   ├── 03-server-statefulset.yaml
│   │   ├── 04-server-service.yaml
│   │   ├── 05-bundle-configmap.yaml
│   │   ├── 06-agent-rbac.yaml
│   │   ├── 07-agent-config.yaml
│   │   ├── 08-agent-daemonset.yaml
│   │   ├── 09-csi-driver.yaml
│   │   └── 10-oidc-discovery-provider.yaml
│   ├── radiantlogic/               ← RL OIDC + token exchange config
│   │   ├── 01-radiantlogic-values.yaml
│   │   ├── 02-token-exchange-config.yaml
│   │   └── README.md
│   └── workloads/
│       ├── 01-caller.yaml
│       ├── 02-callee.yaml
│       └── 03-spire-registration-job.yaml
└── scripts/
    ├── 00-kind-up.sh
    ├── 01-deploy-spire.sh
    ├── 02-deploy-radiantlogic.sh
    ├── 03-register-workloads.sh
    ├── 04-deploy-apps.sh
    ├── 05-run-demo.sh
    └── 99-teardown.sh
```

---

## Prerequisites

- Docker + `kind` (or any k8s ≥ 1.27 cluster you control)
- `kubectl`, `helm` ≥ 3.12
- `make`
- A RadiantLogic IDM v8.1 license + container access (per
  https://developer.radiantlogic.com/idm/v8.1/installation/self-managed/ )

> **Note on RadiantLogic licensing.** RL IDM is commercial; this repo provides
> the configuration needed but you must supply the image + license. See
> `manifests/radiantlogic/README.md` for the exact admin-console steps.
> If you don't have an RL license, the same flow runs against Keycloak — see
> "Keycloak fallback" at the end of this README.

---

## Run the demo

```bash
# 1. Bring up a kind cluster + the SPIFFE CSI driver
make kind-up

# 2. Deploy SPIRE (server, agent, OIDC discovery provider)
make spire

# 3. Deploy RadiantLogic and configure the SPIRE federation + token-exchange
make radiantlogic

# 4. Register the caller and callee in SPIRE (creates registration entries)
make register

# 5. Build and deploy the two demo workloads
make apps

# 6. Run the end-to-end demo (kubectl exec into caller, hit callee, watch logs)
make demo
```

Expected `make demo` output (abridged):

```
==> caller: fetched JWT-SVID
    spiffe_id=spiffe://example.org/ns/apps/sa/caller
    audience=[radiantlogic]
    expires_in=300s

==> caller: POST https://radiantlogic.radiantlogic.svc/oauth2/token
    grant_type=urn:ietf:params:oauth:grant-type:token-exchange
    subject_token_type=urn:ietf:params:oauth:token-type:jwt
    requested audience=spiffe://example.org/ns/apps/sa/callee

==> RL: 200 OK
    issued_token_type=urn:ietf:params:oauth:token-type:access_token
    access_token=eyJraWQ...
    expires_in=300s

==> caller: GET https://callee.apps.svc/protected
    Authorization: Bearer eyJraWQ...

==> callee: token validated via RL JWKS
    sub=spiffe://example.org/ns/apps/sa/caller
    aud=spiffe://example.org/ns/apps/sa/callee
    iss=https://radiantlogic.example.com
==> callee: 200 {"who-are-you":"spiffe://example.org/ns/apps/sa/caller"}
```

---

## Identity model

| Component | Identity |
|---|---|
| Trust domain | `example.org` |
| Caller workload | `spiffe://example.org/ns/apps/sa/caller` |
| Callee workload | `spiffe://example.org/ns/apps/sa/callee` |
| SPIRE OIDC issuer | `https://oidc-discovery.spire.svc` (cluster-internal) |
| RadiantLogic issuer | `https://radiantlogic.example.com` (configurable) |
| RL token audience | `spiffe://example.org/ns/apps/sa/<callee>` |

The caller's **k8s ServiceAccount** is the workload selector that SPIRE Agent
uses to decide whether to mint an SVID. No secrets are mounted into the pod;
the SVID is fetched at runtime over the Workload API socket
(`/run/spire/agent-sockets/spire-agent.sock`).

---

## Federation: how RL trusts SPIRE

1. SPIRE runs an **OIDC Discovery Provider** sidecar that publishes
   `/.well-known/openid-configuration` and `/keys` (JWKS).
2. RadiantLogic is configured (see `manifests/radiantlogic/02-token-exchange-config.yaml`)
   with:
   - **External IdP** = SPIRE, issuer URL = `https://oidc-discovery.spire.svc`,
     JWKS URL = `https://oidc-discovery.spire.svc/keys`
   - **Token-exchange endpoint** enabled, accepting
     `subject_token_type=urn:ietf:params:oauth:token-type:jwt`
   - **Subject mapping**: the `sub` claim of the SVID (a SPIFFE ID) becomes
     the `sub` of the issued RL access token
3. RL signs the issued access token with its own keypair; downstream services
   trust **only RL's** JWKS — they don't need to know SPIFFE exists.

---

## Keycloak fallback (no RL license required)

If you want to validate the architecture without an RL license, run
`make USE_KEYCLOAK=1 radiantlogic` instead. This deploys Keycloak with the same
realm config (token exchange + SPIRE-as-IdP). The caller and callee code are
unchanged — only the issuer URL differs.

---

## Cleanup

```bash
make teardown
```

---

## Further reading

- SPIRE k8s install: https://spiffe.io/docs/latest/deploying/install-server/
- RadiantLogic self-managed: https://developer.radiantlogic.com/idm/v8.1/installation/self-managed/
- RFC 8693 OAuth 2.0 Token Exchange: https://datatracker.ietf.org/doc/html/rfc8693
- SPIFFE JWT-SVID spec: https://github.com/spiffe/spiffe/blob/main/standards/JWT-SVID.md
