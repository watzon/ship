package secrets

import (
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func caddyScopeConfig(token string) *config.Config {
	cfg := &config.Config{Services: map[string]config.Service{"web": {Secrets: []string{"WEB_KEY"}}}}
	cfg.Ingress.Caddy.OnDemandTLS.Ask = config.OnDemandTLSAsk{Service: "web", Path: "/ask", TokenSecret: token}
	return cfg
}

func TestRenderScopedForEnvRendersCaddyAskToken(t *testing.T) {
	dir := t.TempDir()
	identity, identityFile := newTestIdentityFile(t, dir, "identity.txt")
	opts := SourceOptions{EnvName: "production", StateDir: dir, IdentityFile: identityFile, SkipProcessEnv: true}
	if err := InitStore(opts, identity.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	if err := SetStoredSecret(opts, "", "WEB_KEY", "web-value"); err != nil {
		t.Fatal(err)
	}

	if _, err := RenderScopedForEnv(caddyScopeConfig("SHIP_TLS_ASK_TOKEN"), opts); err == nil || !strings.Contains(err.Error(), "missing secrets: SHIP_TLS_ASK_TOKEN") {
		t.Fatalf("missing ask token error = %v", err)
	}
	if err := SetStoredSecret(opts, "", "SHIP_TLS_ASK_TOKEN", "ask-value"); err != nil {
		t.Fatal(err)
	}
	rendered, err := RenderScopedForEnv(caddyScopeConfig("SHIP_TLS_ASK_TOKEN"), opts)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rendered.Scopes[CaddyScope].Content, "SHIP_TLS_ASK_TOKEN=ask-value\n"; got != want {
		t.Fatalf("caddy scope content = %q, want %q", got, want)
	}
	if strings.Contains(rendered.Scopes["service-web"].Content, "SHIP_TLS_ASK_TOKEN") {
		t.Fatalf("ask token leaked into the service scope: %q", rendered.Scopes["service-web"].Content)
	}
	if rendered.Digests[CaddyScope+":SHIP_TLS_ASK_TOKEN"] != Digest("ask-value") {
		t.Fatalf("digests = %#v", rendered.Digests)
	}

	without, err := RenderScopedForEnv(caddyScopeConfig(""), opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := without.Scopes[CaddyScope]; ok {
		t.Fatal("caddy scope rendered without token_secret")
	}
}

func TestCaddyEnvFilePath(t *testing.T) {
	if got := CaddyEnvFilePath(caddyScopeConfig(""), "production"); got != "" {
		t.Fatalf("path without token = %q", got)
	}
	if got, want := CaddyEnvFilePath(caddyScopeConfig("SHIP_TLS_ASK_TOKEN"), "production"), RemoteEnvFilePath("production", CaddyScope); got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
}
