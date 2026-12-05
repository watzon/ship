package ingress

import (
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func globalOptionsConfig(email string) *config.Config {
	return &config.Config{
		Ingress: config.IngressConfig{Caddy: config.CaddyConfig{Email: email}},
		Services: map[string]config.Service{
			"web": {
				Ports: []int{3000},
				Ingress: &config.Ingress{
					Domains:   []string{"Example.COM", "www.Example.com."},
					Redirects: []config.IngressRedirect{{From: []string{"Old.Example.com"}, To: "https://example.com"}},
				},
			},
		},
	}
}

func TestGlobalOptionsBlock(t *testing.T) {
	replicas := []Replica{{Service: "web", Host: "10.0.0.1", Port: 3000}}
	const block = "{\n\temail ops@example.com\n}\n\n"
	generators := map[string]func(*config.Config) string{
		"proxy": func(cfg *config.Config) string { return GenerateCaddyfileFromReplicas(cfg, replicas) },
		"maintenance": func(cfg *config.Config) string {
			return GenerateMaintenanceCaddyfile(cfg, "down")
		},
	}
	for name, gen := range generators {
		t.Run(name, func(t *testing.T) {
			without := gen(globalOptionsConfig(""))
			if strings.HasPrefix(without, "{") || strings.Contains(without, "email") {
				t.Fatalf("unexpected global options without email:\n%s", without)
			}
			if blank := gen(globalOptionsConfig("  \t")); blank != without {
				t.Fatalf("blank email changed output:\n%s", blank)
			}
			with := gen(globalOptionsConfig(" ops@example.com "))
			if with != block+without {
				t.Fatalf("with email = %q, want %q", with, block+without)
			}
			if !strings.Contains(with, "Example.COM, www.Example.com. {") && !strings.Contains(with, "Example.COM, www.Example.com {") {
				t.Fatalf("user spelling not preserved:\n%s", with)
			}
		})
	}
}

func TestMaintenanceMatchesProxyGlobalOptions(t *testing.T) {
	cfg := globalOptionsConfig("ops@example.com")
	proxy := GenerateCaddyfileFromReplicas(cfg, []Replica{{Service: "web", Host: "10.0.0.1", Port: 3000}})
	maint := GenerateMaintenanceCaddyfile(cfg, "")
	const block = "{\n\temail ops@example.com\n}\n\n"
	if !strings.HasPrefix(proxy, block) || !strings.HasPrefix(maint, block) {
		t.Fatalf("global options differ:\n%s\n---\n%s", proxy, maint)
	}
}

func TestNoSitesNoGlobalOptions(t *testing.T) {
	cfg := &config.Config{Ingress: config.IngressConfig{Caddy: config.CaddyConfig{Email: "ops@example.com"}}}
	if got := GenerateCaddyfileFromReplicas(cfg, nil); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := GenerateMaintenanceCaddyfile(cfg, ""); got != "" {
		t.Fatalf("got %q", got)
	}
}
