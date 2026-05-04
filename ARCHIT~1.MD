# Architecture & Threat Model

This document explains *why* each piece exists, the trust boundaries, and the
threat model. Read the top-level `README.md` first.

## 1. Trust boundaries

```
        ┌────────────────────────────────────────────────────────┐
        │  Cluster operator (Trust Anchor for SPIRE)             │
        │  - controls k8s API server                             │
        │  - issues service account tokens (PSAT)                │
        └────────────────────────────────────────────────────────┘
                              │ k8s_psat node attestation
                              ▼
        ┌────────────────────────────────────────────────────────┐
        │  SPIRE Server                                          │
        │  - has its own root CA (trust domain example.org)      │
        │  - decides which workloads get which SPIFFE ID         │
        │  - signs JWT-SVIDs                                     │
        └────────────────────────────────────────────────────────┘
                              │ workload attestation
                              ▼ (k8s pod selectors)
        ┌────────────────────────────────────────────────────────┐
        │  Workload (caller / callee pod)                        │
        │  - holds NO secrets                                    │
        │  - has the Workload API socket (read-only CSI mount)   │
        └────────────────────────────────────────────────────────┘

        ┌────────────────────────────────────────────────────────┐
        │  RadiantLogic IDM                                      │
        │  - has its own signing keypair                         │
        │  - trusts SPIRE's JWKS (federation)                    │
        │  - applies policy to token-exchange requests           │
        └────────────────────────────────────────────────────────┘
```

There are two **independent** signing roots: SPIRE's keys and RadiantLogic's
keys. RL trusts SPIRE for the *subject_token* during exchange, but RL signs
the *access_token* itself.

## 2. Why token exchange (RFC 8693)?

You could imagine three alternative designs. Here's why we chose token exchange:

| Design | Pro | Con |
|---|---|---|
| Workload uses SVID directly (no exchange) | Simplest; one identity system | Every downstream service must understand SPIFFE; no policy layer; cross-org calls impossible |
| Workload holds an OIDC client_credentials secret | Familiar; works with any OIDC RP | Long-lived secrets in pods; rotation pain; identity ≠ workload |
| **Token exchange (this PoC)** | Workload has zero static secrets; RL applies policy; downstream services see standard OIDC tokens | One extra hop per call (mitigated by short-term caching) |

## 3. Sequence with claim flow

```
Step 1: SVID issuance (cold path, ~5 min cache)
─────────────────────────────────────────────
  caller   ──FetchJWTSVID(audience="radiantlogic")──►  SPIRE Agent
                                                          │
                                                          │ already attested
                                                          │ this pod
                                                          ▼
                                                       SPIRE Server (cached)
  caller   ◄──── JWT-SVID ────────────────────────────────
  
  JWT-SVID claims:
    iss = https://oidc-discovery.spire.svc
    sub = spiffe://example.org/ns/apps/sa/caller
    aud = ["radiantlogic"]
    exp = now + 300s
    iat = now

Step 2: Token exchange (cold path, cached for SVID lifetime - 30s)
──────────────────────────────────────────────────────────────────
  POST https://radiantlogic.example.com/oauth2/token
  Content-Type: application/x-www-form-urlencoded

    grant_type           = urn:ietf:params:oauth:grant-type:token-exchange
    subject_token        = <JWT-SVID>
    subject_token_type   = urn:ietf:params:oauth:token-type:jwt
    requested_token_type = urn:ietf:params:oauth:token-type:access_token
    audience             = spiffe://example.org/ns/apps/sa/callee
    scope                = api.read

  RL processing:
    1. Validate subject_token signature against SPIRE JWKS
    2. Verify aud=["radiantlogic"] in subject_token
    3. Look up SPIFFE-ID-to-principal mapping (policy)
    4. Authorize: caller may request audience=callee + scope=api.read?
    5. Mint access_token signed by RL key

  Response (HTTP 200):
    {
      "access_token":      "<RL-signed JWT>",
      "issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
      "token_type":        "Bearer",
      "expires_in":        300,
      "scope":             "api.read"
    }

  RL access_token claims:
    iss = https://radiantlogic.example.com
    sub = spiffe://example.org/ns/apps/sa/caller   ← preserves SPIFFE identity
    aud = spiffe://example.org/ns/apps/sa/callee
    scope = "api.read"
    act = { sub: "spiffe://example.org/ns/apps/sa/caller" }  ← actor claim per RFC 8693
    exp = now + 300s

Step 3: Resource call (hot path, repeats while token valid)
───────────────────────────────────────────────────────────
  GET https://callee.apps.svc/protected
  Authorization: Bearer <RL access_token>

  callee:
    1. Fetch RL JWKS (cached 1h)
    2. Validate signature
    3. Verify iss = "https://radiantlogic.example.com"
    4. Verify aud contains its own SPIFFE ID
    5. Verify exp not in past
    6. (Optional) Match scope against required scope
    7. Return 200 with sub claim echoed back
```

## 4. Threat model

| Threat | Mitigation |
|---|---|
| Stolen pod / container escape replays SVIDs | SVIDs are 5-min lived; new pods need re-attestation; node attestation binds SVID to a specific node |
| Replay of issued access_token by another workload | `aud` claim in access_token bound to a specific callee SPIFFE ID; token bound to short TTL |
| Compromised SPIRE Server | Catastrophic — full trust domain compromise. Mitigate with HA, key isolation, DB encryption |
| Compromised RL signing key | All issued access_tokens forgeable. Mitigate with HSM-backed keys + frequent rotation |
| Workload requests SVID for a SPIFFE ID it shouldn't have | SPIRE registration entries use k8s selectors (sa, namespace) — pod can only get SVIDs explicitly registered for it |
| MITM between caller and RL | TLS to RL endpoint; RL cert pinned via cluster CA |
| Token exchange grant abuse | RL policy decides which SPIFFE IDs may exchange for which audiences/scopes |

## 5. Operational notes

- **Caching.** Caller caches SVID until 30s before expiry; caches RL access
  token similarly. The Go reference implementation uses
  `go-spiffe/v2`'s `jwtsvid.Source` for the former and a simple in-memory
  TTL cache for the latter.
- **Clock skew.** Both validators allow ±30s clock skew (configurable).
- **Bundle rotation.** SPIRE rotates its CA on a schedule; the OIDC Discovery
  Provider re-publishes JWKS; RL refetches per its `jwks_uri` cache TTL.
  No manual ops are required.
- **Multi-cluster.** Each cluster has its own trust domain and SPIRE Server.
  RL can federate multiple SPIRE issuers as separate external IdPs and route
  by `iss` claim during token exchange.

## 6. Production gaps to close

This is a PoC. Before running for real you'll want:

- HA SPIRE Server with a real datastore (PostgreSQL), not the bundled SQLite
- SPIRE Server signing keys backed by a KMS (AWS KMS, GCP KMS, HashiCorp Vault)
- mTLS to RL's `/token` endpoint, not just TLS
- RL admin console hardened, MFA, audit log shipped to SIEM
- Network policies confining caller→RL and caller→callee traffic
- Pod Security Standards "restricted" on the apps namespace
- A real workload entry registrar (e.g. spire-controller-manager) instead of
  the one-shot Job in `manifests/workloads/03-spire-registration-job.yaml`
