package planner

import (
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func TestDeploymentPlanShowsOnDemandIngress(t *testing.T) {
	on := true
	cfg := sampleConfig()
	svc := cfg.Services["web"]
	svc.Scale = 1
	svc.Ingress = &config.Ingress{Domains: []string{"example.com", "*.Example.com"}, OnDemand: &on}
	cfg.Services["web"] = svc
	cfg.Ingress.Caddy.OnDemandTLS.Ask = config.OnDemandTLSAsk{Service: "web", Path: "/_fletch/tls/ask"}
	plan, err := DeploymentPlan(cfg, "production")
	if err != nil {
		t.Fatal(err)
	}
	if text := plan.String(); !strings.Contains(text, "ingress web: example.com, *.Example.com, on-demand TLS (https://)") {
		t.Fatalf("plan missing on-demand ingress:\n%s", text)
	}
}
