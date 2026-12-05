package cli

import (
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/ingress"
	"github.com/watzon/ship/internal/scheduler"
	"github.com/watzon/ship/internal/secrets"
)

func TestServiceSecretEnvFilesWritesCaddyTokenToIngressHosts(t *testing.T) {
	on := true
	cfg := &config.Config{
		Project: "demo",
		Services: map[string]config.Service{
			"web":    {Pool: "web", Scale: 1, Ports: []int{3000}, Secrets: []string{"WEB_KEY"}, Ingress: &config.Ingress{OnDemand: &on}},
			"worker": {Pool: "worker", Scale: 1},
		},
	}
	cfg.Ingress.Caddy.OnDemandTLS.Ask = config.OnDemandTLSAsk{Service: "web", Path: "/ask", TokenSecret: "SHIP_TLS_ASK_TOKEN"}
	hosts := []scheduler.Host{
		{Name: "ingress-1", Pool: "ingress"},
		{Name: "web-1", Pool: "web"},
		{Name: "worker-1", Pool: "worker"},
	}
	const tokenValue = "ask-token-value"
	rendered := secrets.ScopedRenderedEnvFiles{Scopes: map[string]secrets.RenderedEnvFile{
		"service-web":      {Content: "WEB_KEY=web-value\n"},
		secrets.CaddyScope: {Content: "SHIP_TLS_ASK_TOKEN=" + tokenValue + "\n"},
	}}
	_, writes, err := serviceSecretEnvFiles(cfg, hosts, "production", rendered)
	if err != nil {
		t.Fatal(err)
	}
	caddyPath := secrets.CaddyEnvFilePath(cfg, "production")
	var caddyWrites []remoteSecretFile
	for _, write := range writes {
		if write.Path == caddyPath {
			caddyWrites = append(caddyWrites, write)
		}
	}
	if len(caddyWrites) != 1 || caddyWrites[0].Host.Name != "ingress-1" || caddyWrites[0].Content != "SHIP_TLS_ASK_TOKEN="+tokenValue+"\n" {
		t.Fatalf("caddy secret writes = %+v, want one write to ingress-1", caddyWrites)
	}
	placements, err := scheduler.PlaceServicesOnHosts(cfg, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if file := ingress.GenerateCaddyfile(cfg, hosts, placements); strings.Contains(file, tokenValue) || !strings.Contains(file, "{env.SHIP_TLS_ASK_TOKEN}") {
		t.Fatalf("caddyfile must reference the token by env name only:\n%s", file)
	}
}
