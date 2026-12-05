package config

import (
	"strings"
	"testing"
)

func ingressDomainTestConfig(services map[string]Service) *Config {
	return &Config{
		Project:  "x",
		Registry: "ghcr.io/acme/x",
		Environments: map[string]Environment{
			"production": {
				Provider: ProviderConfig{Hetzner: &HetznerConfig{Location: "ash", ServerType: "cpx31", Image: "ubuntu-24.04", SSHAllowedCIDRs: []string{"0.0.0.0/0"}}},
				Hosts:    HostsConfig{Pools: map[string]Pool{"web": {Count: 1}}},
			},
		},
		Services: services,
	}
}

func ingressDomainService(ing *Ingress) Service {
	return Service{Pool: "web", Scale: 1, Image: ImageSpec{Ref: "ghcr.io/acme/x:web"}, Ingress: ing}
}

func TestValidateIngressDomainNames(t *testing.T) {
	tests := []struct {
		name   string
		domain string
		want   string
	}{
		{"plain", "example.com", ""},
		{"mixed case", "Example.COM", ""},
		{"trailing dot", "example.com.", ""},
		{"empty", "", "is required"},
		{"whitespace", "exa mple.com", "cannot contain whitespace"},
		{"https scheme", "https://example.com", "scheme"},
		{"http scheme", "http://example.com", "scheme"},
		{"port", "example.com:8080", "port"},
		{"path", "example.com/app", "path, query, or fragment"},
		{"query", "example.com?x=1", "path, query, or fragment"},
		{"fragment", "example.com#top", "path, query, or fragment"},
		{"ipv4", "127.0.0.1", "IP address"},
		{"ipv6", "::1", "IP address"},
		{"bracketed ipv6", "[::1]", "IP address"},
		{"ipv4 trailing dot", "127.0.0.1.", "IP address"},
		{"comma list", "example.com,evil.com", "not valid in a domain name"},
		{"brackets", "[example.com]", "not valid in a domain name"},
		{"open brace", "example.com{", "not valid in a domain name"},
		{"nbsp", "example.com\u00a0", "cannot contain whitespace"},
		{"leading wildcard", "*.example.com", "wildcard"},
		{"inner wildcard", "foo.*.com", "wildcard"},
		{"bare wildcard", "*", "wildcard"},
		{"leading dot", ".example.com", "empty DNS label"},
		{"double dot", "a..example.com", "empty DNS label"},
		{"only dot", ".", "empty DNS label"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, where := range []string{"domains", "redirects"} {
				ing := &Ingress{Domains: []string{"other.example"}}
				if where == "domains" {
					ing.Domains = []string{tt.domain}
				} else {
					ing.Redirects = []IngressRedirect{{From: []string{tt.domain}, To: "https://other.example"}}
				}
				err := ingressDomainTestConfig(map[string]Service{"web": ingressDomainService(ing)}).Validate()
				if tt.want == "" {
					if err != nil {
						t.Fatalf("%s: unexpected error: %v", where, err)
					}
					continue
				}
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("%s: error = %v, want substring %q", where, err, tt.want)
				}
			}
		})
	}
}

func TestValidateIngressDomainDuplicates(t *testing.T) {
	redirect := func(to string, from ...string) []IngressRedirect {
		return []IngressRedirect{{From: from, To: to}}
	}
	tests := []struct {
		name     string
		services map[string]Service
		want     string
	}{
		{
			name:     "within service by case",
			services: map[string]Service{"web": ingressDomainService(&Ingress{Domains: []string{"example.com", "EXAMPLE.com"}})},
			want:     "duplicates domain",
		},
		{
			name: "across services by case and trailing dot",
			services: map[string]Service{
				"a": ingressDomainService(&Ingress{Domains: []string{"Example.COM"}}),
				"b": ingressDomainService(&Ingress{Domains: []string{"example.com."}}),
			},
			want: "duplicates domain",
		},
		{
			name: "across redirects",
			services: map[string]Service{
				"a": ingressDomainService(&Ingress{Domains: []string{"a.example"}, Redirects: redirect("https://a.example", "old.example")}),
				"b": ingressDomainService(&Ingress{Domains: []string{"b.example"}, Redirects: redirect("https://b.example", "OLD.example.")}),
			},
			want: "duplicates domain",
		},
		{
			name: "domain and redirect across services",
			services: map[string]Service{
				"a": ingressDomainService(&Ingress{Domains: []string{"a.example"}}),
				"b": ingressDomainService(&Ingress{Domains: []string{"b.example"}, Redirects: redirect("https://b.example", "A.example.")}),
			},
			want: "conflicts with proxied domain",
		},
		{
			name: "redirect and domain across services",
			services: map[string]Service{
				"a": ingressDomainService(&Ingress{Domains: []string{"a.example"}, Redirects: redirect("https://a.example", "b.example")}),
				"b": ingressDomainService(&Ingress{Domains: []string{"B.example"}}),
			},
			want: "duplicates domain",
		},
		{
			name: "distinct domains",
			services: map[string]Service{
				"a": ingressDomainService(&Ingress{Domains: []string{"a.example"}}),
				"b": ingressDomainService(&Ingress{Domains: []string{"b.example"}, Redirects: redirect("https://b.example", "www.b.example")}),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ingressDomainTestConfig(tt.services).Validate()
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

func TestValidateIngressDomainsPreserveSpelling(t *testing.T) {
	cfg := ingressDomainTestConfig(map[string]Service{"web": ingressDomainService(&Ingress{
		Domains:   []string{"Example.COM."},
		Redirects: []IngressRedirect{{From: []string{"WWW.Example.com"}, To: "https://example.com"}},
	})})
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ing := cfg.Services["web"].Ingress
	if ing.Domains[0] != "Example.COM." || ing.Redirects[0].From[0] != "WWW.Example.com" {
		t.Fatalf("spelling rewritten: %v %v", ing.Domains, ing.Redirects[0].From)
	}
}

func TestValidateCaddyEmail(t *testing.T) {
	tests := []struct {
		name  string
		email string
		want  string
	}{
		{"valid", "ops@example.com", ""},
		{"empty ok", "", ""},
		{"newline injection", "ops@example.com\n\tadmin off", "bare email"},
		{"extra token", "ops@example.com extra", "bare email"},
		{"brace", "ops@example.com}", "bare email"},
		{"display name", "Ops <ops@example.com>", "bare email"},
		{"unicode space", "ops@example.com\u00a0", "bare email"},
		{"hash", "ops@example.com#x", "bare email"},
		{"no domain", "ops", "bare email"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := map[string]Service{"web": ingressDomainService(&Ingress{Domains: []string{"example.com"}})}
			root := ingressDomainTestConfig(svc)
			root.Ingress.Caddy.Email = tt.email
			env := ingressDomainTestConfig(svc)
			e := env.Environments["production"]
			e.Ingress.Caddy.Email = tt.email
			env.Environments["production"] = e
			for name, cfg := range map[string]*Config{"root": root, "env": env} {
				err := cfg.Validate()
				if tt.want == "" {
					if err != nil {
						t.Fatalf("%s: unexpected error: %v", name, err)
					}
					continue
				}
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("%s: error = %v, want substring %q", name, err, tt.want)
				}
			}
		})
	}
}
