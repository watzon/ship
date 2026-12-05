package planner

import (
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/ingress"
)

func TestDeploymentPlanShowsDNSChallengeImageBuild(t *testing.T) {
	cfg := sampleConfig()
	svc := cfg.Services["web"]
	svc.Scale = 1
	svc.Ingress = &config.Ingress{Domains: []string{"example.com", "*.example.com"}}
	cfg.Services["web"] = svc
	cfg.Ingress.Caddy.DNSChallenge = config.DNSChallengeConfig{
		Provider: "cloudflare",
		Env:      map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"},
	}
	plan, err := DeploymentPlan(cfg, "production")
	if err != nil {
		t.Fatal(err)
	}
	image := ingress.CaddyDNSImageSpec(config.DefaultCaddyImage, "cloudflare").Image
	text := plan.String()
	step := "caddy-image caddy: " + image + ": build caddy:2 with github.com/caddy-dns/cloudflare on ingress hosts that lack it"
	if !strings.Contains(text, step) {
		t.Fatalf("plan missing DNS image build:\n%s", text)
	}
	if strings.Index(text, step) > strings.Index(text, "ingress web:") {
		t.Fatalf("image build must come before ingress:\n%s", text)
	}

	svc.Ingress = &config.Ingress{Domains: []string{"example.com"}}
	cfg.Services["web"] = svc
	plan, err = DeploymentPlan(cfg, "production")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.String(), "caddy-image") {
		t.Fatalf("no wildcard domains, no image build:\n%s", plan.String())
	}
}
