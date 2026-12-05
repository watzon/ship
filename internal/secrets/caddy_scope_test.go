package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func caddyScopeConfig(token string) *config.Config {
	on := true
	cfg := &config.Config{Services: map[string]config.Service{"web": {Secrets: []string{"WEB_KEY"}, Ingress: &config.Ingress{OnDemand: &on}}}}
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

const inheritedTokenYAML = `project: x
registry: ghcr.io/acme/x

ingress:
  caddy:
    on_demand_tls:
      ask:
        service: web
        path: /_fletch/tls/ask
        token_secret: SHIP_TLS_ASK_TOKEN

environments:
  production:
    provider:
      hetzner:
        location: ash
        server_type: cpx31
        image: ubuntu-24.04
        ssh_allowed_cidrs: [0.0.0.0/0]
    hosts:
      pools:
        web:
          count: 1
  staging:
    provider:
      hetzner:
        location: ash
        server_type: cpx31
        image: ubuntu-24.04
        ssh_allowed_cidrs: [0.0.0.0/0]
    hosts:
      pools:
        web:
          count: 1
    services:
      web:
        ingress:
          on_demand: false

services:
  web:
    image:
      ref: ghcr.io/acme/x:web
    pool: web
    scale: 1
    ports: [8080]
    ingress:
      domains: [platform.com]
      on_demand: true
`

func TestCaddyScopeSkippedWhenEnvironmentDisablesOnDemand(t *testing.T) {
	path := filepath.Join(t.TempDir(), config.DefaultConfigFile)
	if err := os.WriteFile(path, []byte(inheritedTokenYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for envName, wantActive := range map[string]bool{"production": true, "staging": false} {
		resolved, _, err := cfg.ResolveEnvironment(envName)
		if err != nil {
			t.Fatal(err)
		}
		if got := resolved.Ingress.Caddy.OnDemandTLS.Ask.TokenSecret; got != "SHIP_TLS_ASK_TOKEN" {
			t.Fatalf("%s token_secret = %q, want it inherited from root", envName, got)
		}
		scopes, err := RequiredScopes(resolved)
		if err != nil {
			t.Fatal(err)
		}
		_, hasScope := scopes[CaddyScope]
		envFile := CaddyEnvFilePath(resolved, envName)
		if wantActive {
			if !hasScope || envFile != RemoteEnvFilePath(envName, CaddyScope) {
				t.Fatalf("%s: scopes = %#v, env file = %q; want the caddy scope", envName, scopes, envFile)
			}
			continue
		}
		if hasScope || envFile != "" {
			t.Fatalf("%s disables on_demand: scopes = %#v, env file = %q; want no caddy scope", envName, scopes, envFile)
		}
	}
}
