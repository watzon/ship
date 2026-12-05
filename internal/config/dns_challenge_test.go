package config

import (
	"reflect"
	"strings"
	"testing"
)

const dnsChallengeYAML = `project: x
registry: ghcr.io/acme/x

ingress:
  caddy:
    dns_challenge:
      provider: cloudflare
      env:
        CF_API_TOKEN: secret:CLOUDFLARE_API_TOKEN
        CF_ZONE_TOKEN: secret:CLOUDFLARE_ZONE_TOKEN

environments:
  production:
    provider:
      hetzner:
        location: ash
        server_type: cpx31
        image: ubuntu-24.04
        ssh_allowed_cidrs: [0.0.0.0/0]
    ingress:
      caddy:
        dns_challenge:
          env:
            CF_ZONE_TOKEN: secret:PROD_ZONE_TOKEN
            CF_EXTRA: secret:PROD_EXTRA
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
    ingress:
      caddy:
        dns_challenge:
          provider: route53
    hosts:
      pools:
        web:
          count: 1
    services:
      web:
        ingress:
          domains: [staging.platform.com]

services:
  web:
    image:
      ref: ghcr.io/acme/x:web
    pool: web
    scale: 1
    ports: [8080]
    ingress:
      domains:
        - platform.com
        - "*.Platform.com"
`

func TestDNSChallengeParsesAndMergesPerEnvironment(t *testing.T) {
	cfg, err := loadConfigText(t, dnsChallengeYAML)
	if err != nil {
		t.Fatal(err)
	}
	prod, _, err := cfg.ResolveEnvironment("production")
	if err != nil {
		t.Fatal(err)
	}
	wantEnv := map[string]string{
		"CF_API_TOKEN":  "secret:CLOUDFLARE_API_TOKEN",
		"CF_ZONE_TOKEN": "secret:PROD_ZONE_TOKEN",
		"CF_EXTRA":      "secret:PROD_EXTRA",
	}
	dns := prod.Ingress.Caddy.DNSChallenge
	if dns.Provider != "cloudflare" || !reflect.DeepEqual(dns.Env, wantEnv) {
		t.Fatalf("production dns_challenge = %+v, want provider cloudflare env %v", dns, wantEnv)
	}
	if got := cfg.Ingress.Caddy.DNSChallenge.Env["CF_ZONE_TOKEN"]; got != "secret:CLOUDFLARE_ZONE_TOKEN" {
		t.Fatalf("merge mutated the root env map: CF_ZONE_TOKEN = %q", got)
	}
	if _, active := prod.ActiveDNSChallenge(); !active {
		t.Fatal("production serves *.Platform.com with a provider; dns_challenge must be active")
	}
	if got := prod.Services["web"].Ingress.Domains[1]; got != "*.Platform.com" {
		t.Fatalf("wildcard spelling rewritten: %q", got)
	}
	wantSecretEnv := []DNSChallengeEnv{
		{Key: "CF_API_TOKEN", Secret: "CLOUDFLARE_API_TOKEN"},
		{Key: "CF_EXTRA", Secret: "PROD_EXTRA"},
		{Key: "CF_ZONE_TOKEN", Secret: "PROD_ZONE_TOKEN"},
	}
	if got := dns.SecretEnv(); !reflect.DeepEqual(got, wantSecretEnv) {
		t.Fatalf("SecretEnv() = %+v, want %+v", got, wantSecretEnv)
	}

	staging, _, err := cfg.ResolveEnvironment("staging")
	if err != nil {
		t.Fatal(err)
	}
	if got := staging.Ingress.Caddy.DNSChallenge.Provider; got != "route53" {
		t.Fatalf("staging provider = %q, want route53", got)
	}
	if _, active := staging.ActiveDNSChallenge(); active {
		t.Fatal("staging has no wildcard domains; inheriting dns_challenge must not make it active")
	}
}

func dnsChallengeValidationConfig(mutate func(*Config)) *Config {
	cfg := ingressDomainTestConfig(map[string]Service{
		"web": {Pool: "web", Scale: 1, Ports: []int{8080}, Image: ImageSpec{Ref: "ghcr.io/acme/x:web"}, Ingress: &Ingress{
			Domains: []string{"platform.com", "*.platform.com"},
		}},
	})
	cfg.Ingress.Caddy.DNSChallenge = DNSChallengeConfig{
		Provider: "cloudflare",
		Env:      map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"},
	}
	if mutate != nil {
		mutate(cfg)
	}
	return cfg
}

func TestValidateDNSChallenge(t *testing.T) {
	on := true
	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{name: "wildcard with dns_challenge and no on_demand"},
		{name: "multi-var provider", mutate: func(c *Config) {
			c.Ingress.Caddy.DNSChallenge = DNSChallengeConfig{Provider: "route53", Env: map[string]string{
				"AWS_ACCESS_KEY_ID":     "secret:AWS_ACCESS_KEY_ID",
				"AWS_SECRET_ACCESS_KEY": "secret:AWS_SECRET_ACCESS_KEY",
			}}
		}},
		{name: "provider without env", mutate: func(c *Config) { c.Ingress.Caddy.DNSChallenge.Env = nil }},
		{name: "provider names with digits, dash, underscore", mutate: func(c *Config) { c.Ingress.Caddy.DNSChallenge.Provider = "dns_made-easy2" }},
		{name: "combined with on_demand", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) { s.Ingress.OnDemand = &on })
			c.Ingress.Caddy.OnDemandTLS.Ask = OnDemandTLSAsk{Service: "web", Path: "/_fletch/tls/ask", TokenSecret: "SHIP_TLS_ASK_TOKEN"}
		}},
		{name: "env reuses the ask token secret under its own name", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) { s.Ingress.OnDemand = &on })
			c.Ingress.Caddy.OnDemandTLS.Ask = OnDemandTLSAsk{Service: "web", Path: "/ask", TokenSecret: "SHIP_TLS_ASK_TOKEN"}
			c.Ingress.Caddy.DNSChallenge.Env["SHIP_TLS_ASK_TOKEN"] = "secret:SHIP_TLS_ASK_TOKEN"
		}},
		{name: "env key collides with ask token", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) { s.Ingress.OnDemand = &on })
			c.Ingress.Caddy.OnDemandTLS.Ask = OnDemandTLSAsk{Service: "web", Path: "/ask", TokenSecret: "SHIP_TLS_ASK_TOKEN"}
			c.Ingress.Caddy.DNSChallenge.Env["SHIP_TLS_ASK_TOKEN"] = "secret:OTHER"
		}, want: "dns_challenge.env.SHIP_TLS_ASK_TOKEN collides with on_demand_tls.ask.token_secret"},
		{name: "wildcard without provider or on_demand", mutate: func(c *Config) { c.Ingress.Caddy.DNSChallenge = DNSChallengeConfig{} },
			want: `wildcard "*.platform.com" requires ingress.on_demand: true on this service or ingress.caddy.dns_challenge`},
		{name: "env without provider", mutate: func(c *Config) { c.Ingress.Caddy.DNSChallenge.Provider = "" },
			want: "dns_challenge.env requires ingress.caddy.dns_challenge.provider"},
		{name: "wildcard in redirect still rejected", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) {
				s.Ingress.Redirects = []IngressRedirect{{From: []string{"*.old.example"}, To: "https://platform.com"}}
			})
		}, want: `"*.old.example" cannot contain a wildcard`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := dnsChallengeValidationConfig(tt.mutate).Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestValidateDNSChallengeFields(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		env      map[string]string
		want     string
	}{
		{name: "uppercase provider", provider: "Cloudflare", want: "provider"},
		{name: "module path", provider: "github.com/caddy-dns/cloudflare", want: "provider"},
		{name: "slash", provider: "cloud/flare", want: "provider"},
		{name: "dot dot", provider: "..", want: "provider"},
		{name: "leading dash", provider: "-cloudflare", want: "provider"},
		{name: "whitespace", provider: "cloud flare", want: "provider"},
		{name: "caddyfile brace", provider: "cloudflare{", want: "provider"},
		{name: "newline injection", provider: "cloudflare\n}\n:80 {", want: "provider"},
		{name: "too long", provider: strings.Repeat("a", maxDNSProviderLength+1), want: "longer than"},
		{name: "plaintext token", provider: "cloudflare", env: map[string]string{"CF_API_TOKEN": "abc123"}, want: "env.CF_API_TOKEN must name a Ship secret as secret:<NAME>"},
		{name: "empty secret name", provider: "cloudflare", env: map[string]string{"CF_API_TOKEN": "secret:"}, want: "env.CF_API_TOKEN must name a Ship secret"},
		{name: "invalid secret name", provider: "cloudflare", env: map[string]string{"CF_API_TOKEN": "secret:CF-TOKEN"}, want: "env.CF_API_TOKEN must name a Ship secret"},
		{name: "placeholder value", provider: "cloudflare", env: map[string]string{"CF_API_TOKEN": "{env.X}"}, want: "env.CF_API_TOKEN must name a Ship secret"},
		{name: "invalid env key", provider: "cloudflare", env: map[string]string{"CF-API-TOKEN": "secret:CF"}, want: `env key "CF-API-TOKEN" must be an environment variable name`},
		{name: "env key leading digit", provider: "cloudflare", env: map[string]string{"1TOKEN": "secret:CF"}, want: "env key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dns := DNSChallengeConfig{Provider: tt.provider, Env: tt.env}
			root := dnsChallengeValidationConfig(func(c *Config) { c.Ingress.Caddy.DNSChallenge = dns })
			env := dnsChallengeValidationConfig(func(c *Config) {
				e := c.Environments["production"]
				e.Ingress.Caddy.DNSChallenge = dns
				c.Environments["production"] = e
			})
			for where, cfg := range map[string]*Config{"root": root, "env": env} {
				err := cfg.Validate()
				if err == nil || !strings.Contains(err.Error(), "dns_challenge") || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("%s: error = %v, want substring %q", where, err, tt.want)
				}
			}
		})
	}
}
