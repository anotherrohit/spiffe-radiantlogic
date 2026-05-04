// callee is a demo workload exposing /protected. It validates incoming
// RadiantLogic-issued access tokens by:
//
//   1. Parsing the bearer JWT.
//   2. Fetching RL's JWKS (cached).
//   3. Verifying signature, issuer, audience, and expiry.
//   4. Optionally checking required scope.
//
// Note that the callee has zero awareness of SPIFFE — it speaks plain OIDC.
// The SPIFFE ID flows through as the `sub` claim because RadiantLogic's
// token-exchange policy preserves it (see manifests/radiantlogic/02-...).

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

type config struct {
	listenAddr      string
	rlIssuer        string // e.g. https://radiantlogic.example.com
	rlJWKSURL       string // e.g. https://radiantlogic.radiantlogic.svc/oauth2/jwks
	myAudience      string // e.g. spiffe://example.org/ns/apps/sa/callee
	requiredScope   string // e.g. api.read (empty = no scope check)
}

func loadConfig() config {
	return config{
		listenAddr:    getenv("LISTEN_ADDR", ":8080"),
		rlIssuer:      must("RL_ISSUER"),
		rlJWKSURL:     must("RL_JWKS_URL"),
		myAudience:    must("MY_AUDIENCE"),
		requiredScope: getenv("REQUIRED_SCOPE", "api.read"),
	}
}

func main() {
	cfg := loadConfig()
	log.Printf("callee starting; iss=%s aud=%s", cfg.rlIssuer, cfg.myAudience)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// keyfunc handles JWKS fetch + cache + rotation.
	jwks, err := keyfunc.NewDefaultCtx(ctx, []string{cfg.rlJWKSURL})
	if err != nil {
		log.Fatalf("init JWKS from %s: %v", cfg.rlJWKSURL, err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/protected", func(w http.ResponseWriter, r *http.Request) {
		handleProtected(w, r, cfg, jwks.Keyfunc)
	})

	log.Printf("listening on %s", cfg.listenAddr)
	if err := http.ListenAndServe(cfg.listenAddr, mux); err != nil {
		log.Fatalf("ListenAndServe: %v", err)
	}
}

func handleProtected(w http.ResponseWriter, r *http.Request, cfg config, kf jwt.Keyfunc) {
	w.Header().Set("Content-Type", "application/json")

	authz := r.Header.Get("Authorization")
	if !strings.HasPrefix(authz, "Bearer ") {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "missing or malformed Authorization header",
		})
		return
	}
	tokenStr := strings.TrimPrefix(authz, "Bearer ")

	parser := jwt.NewParser(
		jwt.WithIssuedAt(),
		jwt.WithLeeway(30*time.Second),
		jwt.WithIssuer(cfg.rlIssuer),
		jwt.WithAudience(cfg.myAudience),
		jwt.WithValidMethods([]string{"RS256", "ES256"}),
	)

	claims := jwt.MapClaims{}
	tok, err := parser.ParseWithClaims(tokenStr, claims, kf)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error":  "token validation failed",
			"detail": err.Error(),
		})
		return
	}
	if !tok.Valid {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "token not valid"})
		return
	}

	// Optional scope check (RFC 8693 issued tokens carry `scope` as a
	// space-delimited string).
	if cfg.requiredScope != "" {
		if !hasScope(claims, cfg.requiredScope) {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error":         "insufficient scope",
				"required":      cfg.requiredScope,
				"present_scope": claims["scope"],
			})
			return
		}
	}

	sub, _ := claims["sub"].(string)
	act := claims["act"]

	writeJSON(w, http.StatusOK, map[string]any{
		"who_are_you":     sub,           // the original SPIFFE ID
		"act":             act,           // RFC 8693 §4.1 actor claim
		"audience":        claims["aud"],
		"issuer":          claims["iss"],
		"scope":           claims["scope"],
		"expires_at_unix": claims["exp"],
		"message":         fmt.Sprintf("hello %s — request authorized via RadiantLogic", sub),
	})
}

func hasScope(claims jwt.MapClaims, want string) bool {
	raw, ok := claims["scope"].(string)
	if !ok {
		return false
	}
	for _, s := range strings.Split(raw, " ") {
		if s == want {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		log.Printf("encode response: %v", err)
	}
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

