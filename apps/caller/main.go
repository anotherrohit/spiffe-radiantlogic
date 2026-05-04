// caller is a demo workload that:
//
//   1. Fetches a JWT-SVID from the SPIRE Workload API with audience
//      "radiantlogic".
//   2. Exchanges that SVID at RadiantLogic's /token endpoint (RFC 8693) for
//      an RL-issued access token.
//   3. Calls the callee service with the access token.
//
// Usage: it exposes one endpoint, GET /call?audience=<spiffe-id>, that runs
// the full flow on demand. This makes it easy to drive from `kubectl exec`
// (see scripts/05-run-demo.sh).

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/workloadapi"
)

const (
	// SVID audience the workload requests. Must match what the RL token-
	// exchange policy expects in `subject_token.aud`.
	svidAudience = "radiantlogic"

	// RFC 8693 grant + token type URIs.
	grantTypeTokenExchange    = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypeJWT              = "urn:ietf:params:oauth:token-type:jwt"
	tokenTypeAccessToken      = "urn:ietf:params:oauth:token-type:access_token"
)

type config struct {
	listenAddr        string
	rlTokenEndpoint   string // e.g. https://radiantlogic.radiantlogic.svc/oauth2/token
	calleeURL         string // e.g. https://callee.apps.svc/protected
	calleeAudience    string // e.g. spiffe://example.org/ns/apps/sa/callee
	requestedScope    string // e.g. api.read
	rlCABundlePath    string // path to PEM with the RL TLS CA, optional
}

func loadConfig() config {
	c := config{
		listenAddr:      getenv("LISTEN_ADDR", ":8080"),
		rlTokenEndpoint: must("RL_TOKEN_ENDPOINT"),
		calleeURL:       must("CALLEE_URL"),
		calleeAudience:  must("CALLEE_AUDIENCE"),
		requestedScope:  getenv("REQUESTED_SCOPE", "api.read"),
		rlCABundlePath:  getenv("RL_CA_BUNDLE", ""),
	}
	return c
}

func main() {
	cfg := loadConfig()
	log.Printf("caller starting; rl=%s callee=%s aud=%s",
		cfg.rlTokenEndpoint, cfg.calleeURL, cfg.calleeAudience)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Open the Workload API client. The socket path comes from the
	// SPIFFE_ENDPOINT_SOCKET env var, which the SPIFFE CSI driver mount
	// makes available to the pod at /spiffe-workload-api/spire-agent.sock.
	client, err := workloadapi.New(ctx)
	if err != nil {
		log.Fatalf("workloadapi.New: %v", err)
	}
	defer client.Close()

	// Verify we can fetch our own X.509 SVID (proves attestation worked).
	x509svid, err := client.FetchX509SVID(ctx)
	if err != nil {
		log.Fatalf("FetchX509SVID: %v", err)
	}
	log.Printf("caller attested as %s", x509svid.ID)

	httpClient := buildHTTPClient(cfg.rlCABundlePath)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/call", func(w http.ResponseWriter, r *http.Request) {
		runFlow(r.Context(), w, client, httpClient, cfg)
	})

	log.Printf("listening on %s", cfg.listenAddr)
	if err := http.ListenAndServe(cfg.listenAddr, mux); err != nil {
		log.Fatalf("ListenAndServe: %v", err)
	}
}

// runFlow executes the three-step flow and writes a structured trace into
// the HTTP response so the demo script can show what happened.
func runFlow(ctx context.Context, w http.ResponseWriter, wlapi *workloadapi.Client, httpClient *http.Client, cfg config) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	w.Header().Set("Content-Type", "application/json")

	trace := map[string]any{}

	// STEP 1 — JWT-SVID
	svid, err := fetchJWTSVID(ctx, wlapi)
	if err != nil {
		writeErr(w, enc, trace, "fetch_jwt_svid", err)
		return
	}
	trace["step1_jwt_svid"] = map[string]any{
		"spiffe_id":  svid.ID.String(),
		"audience":   svid.Audience,
		"expires_in": time.Until(svid.Expiry).Round(time.Second).String(),
		"jwt":        svid.Marshal(),
	}

	// STEP 2 — token exchange at RadiantLogic
	tokenResp, err := exchangeAtRL(ctx, httpClient, cfg, svid.Marshal())
	if err != nil {
		writeErr(w, enc, trace, "token_exchange", err)
		return
	}
	trace["step2_token_exchange"] = map[string]any{
		"endpoint":          cfg.rlTokenEndpoint,
		"requested_aud":     cfg.calleeAudience,
		"requested_scope":   cfg.requestedScope,
		"issued_token_type": tokenResp.IssuedTokenType,
		"expires_in":        tokenResp.ExpiresIn,
		"access_token":      preview(tokenResp.AccessToken),
	}

	// STEP 3 — call the callee with the RL access token
	body, status, err := callCallee(ctx, httpClient, cfg, tokenResp.AccessToken)
	if err != nil {
		writeErr(w, enc, trace, "call_callee", err)
		return
	}
	trace["step3_call_callee"] = map[string]any{
		"url":       cfg.calleeURL,
		"http_code": status,
		"body":      json.RawMessage(body),
	}

	if err := enc.Encode(trace); err != nil {
		log.Printf("encode response: %v", err)
	}
}

// fetchJWTSVID asks the Workload API for a fresh JWT-SVID with audience
// `svidAudience`. The agent enforces — via attestation — that we only get
// SVIDs for SPIFFE IDs registered against this pod.
func fetchJWTSVID(ctx context.Context, wlapi *workloadapi.Client) (*svidWrapper, error) {
	jwtSVIDs, err := wlapi.FetchJWTSVIDs(ctx, &workloadapi.JWTSVIDParams{
		Audience: svidAudience,
	})
	if err != nil {
		return nil, fmt.Errorf("FetchJWTSVIDs: %w", err)
	}
	if len(jwtSVIDs) == 0 {
		return nil, fmt.Errorf("no JWT-SVIDs returned (no registration entry?)")
	}
	s := jwtSVIDs[0]
	return &svidWrapper{
		ID:       s.ID,
		Audience: s.Audience,
		Expiry:   s.Expiry,
		raw:      s.Marshal(),
	}, nil
}

type svidWrapper struct {
	ID       spiffeid.ID
	Audience []string
	Expiry   time.Time
	raw      string
}

func (s *svidWrapper) Marshal() string { return s.raw }

// exchangeAtRL issues the RFC 8693 token-exchange request to RadiantLogic.
//
// RL processes this as:
//   1. Verify subject_token signature against SPIRE's JWKS (federated IdP).
//   2. Run the token-exchange policy with the SVID claims as input.
//   3. If allowed, mint and return an RL-signed access_token.
func exchangeAtRL(ctx context.Context, hc *http.Client, cfg config, svidJWT string) (*tokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", grantTypeTokenExchange)
	form.Set("subject_token", svidJWT)
	form.Set("subject_token_type", tokenTypeJWT)
	form.Set("requested_token_type", tokenTypeAccessToken)
	form.Set("audience", cfg.calleeAudience)
	if cfg.requestedScope != "" {
		form.Set("scope", cfg.requestedScope)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		cfg.rlTokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("post: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("RL returned %d: %s", resp.StatusCode, string(body))
	}

	var out tokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode token response: %w (body=%s)", err, string(body))
	}
	return &out, nil
}

type tokenResponse struct {
	AccessToken     string `json:"access_token"`
	IssuedTokenType string `json:"issued_token_type"`
	TokenType       string `json:"token_type"`
	ExpiresIn       int    `json:"expires_in"`
	Scope           string `json:"scope"`
}

func callCallee(ctx context.Context, hc *http.Client, cfg config, accessToken string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.calleeURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return body, resp.StatusCode, nil
}

// buildHTTPClient returns an HTTP client with the RL TLS CA loaded if
// provided. In production you'd also do mTLS using an X.509 SVID.
func buildHTTPClient(caPath string) *http.Client {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caPath != "" {
		pem, err := os.ReadFile(caPath)
		if err != nil {
			log.Fatalf("read RL CA bundle %s: %v", caPath, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			log.Fatalf("RL CA bundle had no usable certs")
		}
		tlsCfg.RootCAs = pool
	} else {
		// Demo only: accept the cluster's self-signed cert. Do NOT do this
		// in production — wire in a real CA via RL_CA_BUNDLE.
		tlsCfg.InsecureSkipVerify = true
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsCfg},
	}
}

// helpers

func writeErr(w http.ResponseWriter, enc *json.Encoder, trace map[string]any, step string, err error) {
	w.WriteHeader(http.StatusBadGateway)
	trace["error_step"] = step
	trace["error"] = err.Error()
	_ = enc.Encode(trace)
	log.Printf("flow error in step %s: %v", step, err)
}

func preview(s string) string {
	if len(s) < 32 {
		return s
	}
	return s[:24] + "...(" + fmt.Sprintf("%d", len(s)) + " bytes)"
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func must(k string) string {
	v := os.Getenv(k)
	if v == "" {
		log.Fatalf("required env var %s is unset", k)
	}
	return v
}
