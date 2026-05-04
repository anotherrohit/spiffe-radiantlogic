# RadiantLogic IDM — OIDC + RFC 8693 Token Exchange config

The official RadiantLogic IDM v8.1 self-managed install is documented here:
https://developer.radiantlogic.com/idm/v8.1/installation/self-managed/

This directory contains:

- `01-radiantlogic-values.yaml` — Helm values for the RL chart, plus the OIDC
  + token-exchange config we layer on via a ConfigMap mounted into the IDM pod.
- `02-token-exchange-config.yaml` — the IDM token-exchange policy (the parts
  you can express declaratively) and a Job that posts the rest to RL's admin
  REST API at install time.

## Things you must do once in the RL admin console

The RL admin console doesn't yet expose every knob via API. After
`make radiantlogic` succeeds, log into the admin console (default
`https://radiantlogic.example.com/admin`) and:

1. **Service Providers → OIDC** → confirm the `spiffe-workload-rs` resource
   server exists. Audience patterns: `spiffe://example.org/ns/apps/sa/*`.
2. **Identity Sources → External IdPs** → `spire-trust-domain` should be
   listed with:
   - Issuer: `https://oidc-discovery.spire.svc`
   - JWKS URL: `https://oidc-discovery.spire.svc/keys`
   - Subject claim: `sub` (will be a SPIFFE ID URI)
   - Trusted: yes
3. **Token Service → Token Exchange** → enable
   `urn:ietf:params:oauth:grant-type:token-exchange`. Allowed
   `subject_token_types` should include
   `urn:ietf:params:oauth:token-type:jwt`.
4. **Policy → Token Exchange Policy** → bind the policy in
   `02-token-exchange-config.yaml` (it maps SPIFFE IDs → allowed
   audiences/scopes).

## Image + license

You need:
- An RL IDM container image (typically pulled from RL's customer registry).
  Set `image.repository` and `image.tag` in `01-radiantlogic-values.yaml`.
- An IDM license file. Mount it as a Secret (see `radiantlogic.licenseSecret`
  in the values file).

Without these, the chart install fails with `ImagePullBackOff`. If you don't
have an RL license but want to validate the architecture, run with
`USE_KEYCLOAK=1` — the Makefile will swap in the Keycloak overlay and the
demo end-to-end flow stays identical.
