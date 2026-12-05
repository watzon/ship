package ingress

import (
	"testing"

	"github.com/watzon/ship/internal/config"
)

// TestCaddyfileWithoutOnDemandIsUnchanged pins the exact output for a config
// that uses none of the on-demand TLS fields.
func TestCaddyfileWithoutOnDemandIsUnchanged(t *testing.T) {
	cfg := &config.Config{
		Ingress: config.IngressConfig{Caddy: config.CaddyConfig{Email: "ops@example.com"}},
		Services: map[string]config.Service{
			"web": {
				Ports:  []int{3000},
				Health: config.HealthCheck{HTTP: "/up"},
				Ingress: &config.Ingress{
					Domains:   []string{"www.Example.com", "Example.com"},
					Redirects: []config.IngressRedirect{{From: []string{"old.example.com"}, To: "https://example.com"}},
				},
			},
			"api": {Ports: []int{4000}, Ingress: &config.Ingress{Domains: []string{"api.example.com"}}},
		},
	}
	replicas := []Replica{
		{Service: "web", Host: "10.0.0.2", Port: 3000},
		{Service: "web", Host: "10.0.0.1", Port: 3000},
		{Service: "api", Host: "api", Port: 4000},
	}
	const wantProxy = `{
	email ops@example.com
}

api.example.com {
  encode zstd gzip
  reverse_proxy api:4000 {
    lb_policy round_robin
    lb_try_duration 5s
    fail_duration 30s
    max_fails 1
    unhealthy_status 5xx
  }
}

Example.com, www.Example.com {
  encode zstd gzip
  handle /_ship/health {
    respond "ok" 200
  }
  reverse_proxy 10.0.0.1:3000 10.0.0.2:3000 {
    lb_policy round_robin
    lb_try_duration 5s
    fail_duration 30s
    max_fails 1
    unhealthy_status 5xx
    health_uri /up
  }
}

old.example.com {
  redir https://example.com{uri} 308
}
`
	const wantMaintenance = `{
	email ops@example.com
}

api.example.com {
  encode zstd gzip
  header Cache-Control "no-store"
  respond "down" 503
}

Example.com, www.Example.com {
  encode zstd gzip
  header Cache-Control "no-store"
  respond "down" 503
}
`
	if got := GenerateCaddyfileFromReplicas(cfg, replicas); got != wantProxy {
		t.Fatalf("proxy caddyfile changed\n--- got ---\n%s\n--- want ---\n%s", got, wantProxy)
	}
	if got := GenerateMaintenanceCaddyfile(cfg, "down"); got != wantMaintenance {
		t.Fatalf("maintenance caddyfile changed\n--- got ---\n%s\n--- want ---\n%s", got, wantMaintenance)
	}
}
