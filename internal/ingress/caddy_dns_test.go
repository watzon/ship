package ingress

import (
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func dnsConfig(provider string, env map[string]string) *config.Config {
	return &config.Config{
		Ingress: config.IngressConfig{Caddy: config.CaddyConfig{
			Email:        "ops@platform.com",
			DNSChallenge: config.DNSChallengeConfig{Provider: provider, Env: env},
		}},
		Services: map[string]config.Service{
			"web": {
				Ports:  []int{8080},
				Health: config.HealthCheck{HTTP: "/up"},
				Ingress: &config.Ingress{
					Domains: []string{"Platform.com", "*.Platform.com"},
				},
			},
		},
	}
}

var dnsReplicas = []Replica{
	{Service: "web", Host: "10.0.0.2", Port: 8080},
	{Service: "web", Host: "10.0.0.1", Port: 8080},
}

const emailOnlyGlobal = "{\n\temail ops@platform.com\n}\n\n"

func dnsTLSBlock(directive string) string {
	return "  tls {\n    " + directive + "\n  }\n"
}

func TestDNSChallengeCaddyfileGolden(t *testing.T) {
	tests := []struct {
		name      string
		provider  string
		env       map[string]string
		directive string
	}{
		{name: "single variable", provider: "cloudflare", env: map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"}, directive: "dns cloudflare {env.CF_API_TOKEN}"},
		{name: "several variables", provider: "route53", env: map[string]string{
			"AWS_ACCESS_KEY_ID":     "secret:AWS_ACCESS_KEY_ID",
			"AWS_SECRET_ACCESS_KEY": "secret:AWS_SECRET_ACCESS_KEY",
		}, directive: "dns route53"},
		{name: "no variables", provider: "route53", directive: "dns route53"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := dnsConfig(tt.provider, tt.env)
			want := emailOnlyGlobal +
				"Platform.com {\n" + webProxyBody +
				"*.Platform.com {\n" + dnsTLSBlock(tt.directive) + strings.TrimSuffix(webProxyBody, "\n")
			got := GenerateCaddyfileFromReplicas(cfg, dnsReplicas)
			if got != want {
				t.Fatalf("caddyfile mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
			}
			maintBody := "  encode zstd gzip\n  header Cache-Control \"no-store\"\n  respond \"down\" 503\n}\n"
			wantMaint := emailOnlyGlobal +
				"Platform.com {\n" + maintBody + "\n" +
				"*.Platform.com {\n" + dnsTLSBlock(tt.directive) + maintBody
			if got := GenerateMaintenanceCaddyfile(cfg, "down"); got != wantMaint {
				t.Fatalf("maintenance mismatch\n--- got ---\n%s\n--- want ---\n%s", got, wantMaint)
			}
			for _, file := range []string{got, GenerateMaintenanceCaddyfile(cfg, "down")} {
				if strings.Contains(file, "secret:") || strings.Contains(file, "CLOUDFLARE_API_TOKEN") || strings.Contains(file, "AWS_SECRET_ACCESS_KEY") {
					t.Fatalf("caddyfile names a Ship secret:\n%s", file)
				}
			}
		})
	}
}

func TestDNSChallengeWithOnDemandCaddyfileGolden(t *testing.T) {
	cfg := onDemandConfig("SHIP_TLS_ASK_TOKEN")
	cfg.Ingress.Caddy.DNSChallenge = config.DNSChallengeConfig{
		Provider: "cloudflare",
		Env:      map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"},
	}
	dnsBlock := dnsTLSBlock("dns cloudflare {env.CF_API_TOKEN}")
	want := onDemandGlobal + onDemandAskSite +
		"api.example.com {\n" + askDeny + `  encode zstd gzip
  reverse_proxy 10.0.0.3:9000 {
    lb_policy round_robin
    lb_try_duration 5s
    fail_duration 30s
    max_fails 1
    unhealthy_status 5xx
  }
}

` +
		"Platform.com, admin.platform.com {\n" + askDeny + webProxyBody +
		"*.Platform.com {\n" + dnsBlock + askDeny + webProxyBody +
		"https:// {\n" + onDemandTLSBlock + askDeny + webProxyBody +
		"www.example.com {\n  redir https://example.com{uri} 308\n}\n"
	if got := GenerateCaddyfileFromReplicas(cfg, onDemandReplicas); got != want {
		t.Fatalf("caddyfile mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}

	maintBody := "  encode zstd gzip\n  header Cache-Control \"no-store\"\n  respond \"down\" 503\n}\n\n"
	wantMaint := onDemandGlobal + onDemandAskSite +
		"api.example.com {\n" + askDeny + maintBody +
		"Platform.com, admin.platform.com {\n" + askDeny + maintBody +
		"*.Platform.com {\n" + dnsBlock + askDeny + maintBody +
		"https:// {\n" + onDemandTLSBlock + askDeny + strings.TrimSuffix(maintBody, "\n")
	if got := GenerateMaintenanceCaddyfileFromReplicas(cfg, "down", onDemandReplicas); got != wantMaint {
		t.Fatalf("maintenance mismatch\n--- got ---\n%s\n--- want ---\n%s", got, wantMaint)
	}
}

// TestInactiveDNSChallengeLeavesCaddyfileUnchanged covers an environment
// that inherits dns_challenge but serves no wildcard domains.
func TestInactiveDNSChallengeLeavesCaddyfileUnchanged(t *testing.T) {
	plain := dnsConfig("", nil)
	setWebDomains(plain, "Platform.com", "www.platform.com")
	inherited := dnsConfig("cloudflare", map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"})
	setWebDomains(inherited, "Platform.com", "www.platform.com")
	if got, want := GenerateCaddyfileFromReplicas(inherited, dnsReplicas), GenerateCaddyfileFromReplicas(plain, dnsReplicas); got != want {
		t.Fatalf("inactive dns_challenge changed the caddyfile\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if got, want := GenerateMaintenanceCaddyfile(inherited, "down"), GenerateMaintenanceCaddyfile(plain, "down"); got != want {
		t.Fatalf("inactive dns_challenge changed the maintenance caddyfile\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func setWebDomains(cfg *config.Config, domains ...string) {
	svc := cfg.Services["web"]
	svc.Ingress = &config.Ingress{Domains: domains}
	cfg.Services["web"] = svc
}
