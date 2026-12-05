package secrets

import (
	"reflect"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func caddyDNSScopeConfig(domains ...string) *config.Config {
	cfg := &config.Config{Services: map[string]config.Service{"web": {Secrets: []string{"WEB_KEY"}, Ingress: &config.Ingress{Domains: domains}}}}
	cfg.Ingress.Caddy.DNSChallenge = config.DNSChallengeConfig{
		Provider: "cloudflare",
		Env:      map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"},
	}
	return cfg
}

func caddyDNSStore(t *testing.T, values map[string]string) SourceOptions {
	t.Helper()
	dir := t.TempDir()
	identity, identityFile := newTestIdentityFile(t, dir, "identity.txt")
	opts := SourceOptions{EnvName: "production", StateDir: dir, IdentityFile: identityFile, SkipProcessEnv: true}
	if err := InitStore(opts, identity.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	for name, value := range values {
		if err := SetStoredSecret(opts, "", name, value); err != nil {
			t.Fatal(err)
		}
	}
	return opts
}

func TestRenderScopedForEnvRemapsDNSChallengeSecrets(t *testing.T) {
	opts := caddyDNSStore(t, map[string]string{"WEB_KEY": "web-value"})
	cfg := caddyDNSScopeConfig("platform.com", "*.platform.com")
	if _, err := RenderScopedForEnv(cfg, opts); err == nil || !strings.Contains(err.Error(), "missing secrets: CLOUDFLARE_API_TOKEN") {
		t.Fatalf("missing provider secret error = %v", err)
	}
	if err := SetStoredSecret(opts, "", "CLOUDFLARE_API_TOKEN", "cf-value"); err != nil {
		t.Fatal(err)
	}
	rendered, err := RenderScopedForEnv(cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rendered.Scopes[CaddyScope].Content, "CF_API_TOKEN=cf-value\n"; got != want {
		t.Fatalf("caddy scope content = %q, want %q", got, want)
	}
	if strings.Contains(rendered.Scopes[CaddyScope].Redacted, "cf-value") {
		t.Fatalf("redacted caddy scope shows the value: %q", rendered.Scopes[CaddyScope].Redacted)
	}
	if rendered.Digests[CaddyScope+":CF_API_TOKEN"] != Digest("cf-value") {
		t.Fatalf("digests = %#v", rendered.Digests)
	}
	if strings.Contains(rendered.Scopes["service-web"].Content, "cf-value") {
		t.Fatalf("provider token leaked into the service scope: %q", rendered.Scopes["service-web"].Content)
	}
	if got := CaddyEnvFilePath(cfg, "production"); got != RemoteEnvFilePath("production", CaddyScope) {
		t.Fatalf("CaddyEnvFilePath = %q", got)
	}
}

func TestRenderScopedForEnvCombinesAskTokenAndDNSSecrets(t *testing.T) {
	opts := caddyDNSStore(t, map[string]string{
		"WEB_KEY":               "web-value",
		"SHIP_TLS_ASK_TOKEN":    "ask-value",
		"AWS_KEY":               "key-value",
		"AWS_SECRET":            "secret-value",
		"CLOUDFLARE_API_TOKEN":  "unused",
		"AWS_SECRET_ACCESS_KEY": "wrong-source",
	})
	on := true
	cfg := caddyDNSScopeConfig("*.platform.com")
	svc := cfg.Services["web"]
	svc.Ingress.OnDemand = &on
	cfg.Services["web"] = svc
	cfg.Ingress.Caddy.OnDemandTLS.Ask = config.OnDemandTLSAsk{Service: "web", Path: "/ask", TokenSecret: "SHIP_TLS_ASK_TOKEN"}
	cfg.Ingress.Caddy.DNSChallenge = config.DNSChallengeConfig{Provider: "route53", Env: map[string]string{
		"AWS_ACCESS_KEY_ID":     "secret:AWS_KEY",
		"AWS_SECRET_ACCESS_KEY": "secret:AWS_SECRET",
	}}

	scopes, err := RequiredScopes(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"AWS_KEY", "AWS_SECRET", "SHIP_TLS_ASK_TOKEN"}; !reflect.DeepEqual(scopes[CaddyScope], want) {
		t.Fatalf("caddy scope names = %v, want %v", scopes[CaddyScope], want)
	}
	rendered, err := RenderScopedForEnv(cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := "AWS_ACCESS_KEY_ID=key-value\nAWS_SECRET_ACCESS_KEY=secret-value\nSHIP_TLS_ASK_TOKEN=ask-value\n"
	if got := rendered.Scopes[CaddyScope].Content; got != want {
		t.Fatalf("caddy scope content = %q, want %q", got, want)
	}
}

func TestInactiveDNSChallengeNeedsNoCaddySecrets(t *testing.T) {
	cfg := caddyDNSScopeConfig("platform.com")
	scopes, err := RequiredScopes(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if names, ok := scopes[CaddyScope]; ok {
		t.Fatalf("no wildcard domains, but caddy scope requires %v", names)
	}
	if got := CaddyEnvFilePath(cfg, "production"); got != "" {
		t.Fatalf("CaddyEnvFilePath = %q, want empty", got)
	}
	opts := caddyDNSStore(t, map[string]string{"WEB_KEY": "web-value"})
	if _, err := RenderScopedForEnv(cfg, opts); err != nil {
		t.Fatalf("inactive dns_challenge must not require CLOUDFLARE_API_TOKEN: %v", err)
	}
}

func TestDNSChallengeWithoutEnvNeedsNoCaddySecrets(t *testing.T) {
	cfg := caddyDNSScopeConfig("*.platform.com")
	cfg.Ingress.Caddy.DNSChallenge.Env = nil
	if got := CaddyEnvFilePath(cfg, "production"); got != "" {
		t.Fatalf("CaddyEnvFilePath = %q, want empty", got)
	}
}
