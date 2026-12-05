package ingress

import (
	"regexp"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func TestCaddyBuilderImage(t *testing.T) {
	tests := []struct {
		base string
		want string
	}{
		{"caddy:2", "caddy:2-builder"},
		{"caddy:2.8", "caddy:2.8-builder"},
		{"caddy:2.8.4", "caddy:2.8.4-builder"},
		{"caddy:2.8.4-alpine", "caddy:2.8.4-builder-alpine"},
		{"caddy:2-alpine", "caddy:2-builder-alpine"},
		{"docker.io/library/caddy:2.9.1", "docker.io/library/caddy:2.9.1-builder"},
		{"caddy", "caddy:2-builder"},
		{"caddy:latest", "caddy:2-builder"},
		{"caddy:alpine", "caddy:2-builder"},
		{"caddy:2-builder", "caddy:2-builder"},
		{"caddy:2.8.4-windowsservercore", "caddy:2-builder"},
		{"caddy@sha256:0123456789abcdef", "caddy:2-builder"},
		{"caddy:2.8.4@sha256:0123456789abcdef", "caddy:2-builder"},
		{"ghcr.io/acme/caddy:2.8.4", "caddy:2-builder"},
		{"registry.example.com:5000/caddy", "caddy:2-builder"},
	}
	for _, tt := range tests {
		t.Run(tt.base, func(t *testing.T) {
			if got := CaddyBuilderImage(tt.base); got != tt.want {
				t.Fatalf("CaddyBuilderImage(%q) = %q, want %q", tt.base, got, tt.want)
			}
		})
	}
}

func TestCaddyDNSImageSpec(t *testing.T) {
	spec := CaddyDNSImageSpec("caddy:2.8.4-alpine", "cloudflare")
	const wantDockerfile = `FROM caddy:2.8.4-builder-alpine AS builder
RUN xcaddy build --with github.com/caddy-dns/cloudflare

FROM caddy:2.8.4-alpine
COPY --from=builder /usr/bin/caddy /usr/bin/caddy
`
	if spec.Dockerfile != wantDockerfile {
		t.Fatalf("dockerfile\n--- got ---\n%s\n--- want ---\n%s", spec.Dockerfile, wantDockerfile)
	}
	if spec.BaseImage != "caddy:2.8.4-alpine" || spec.Module != "github.com/caddy-dns/cloudflare" {
		t.Fatalf("spec = %+v", spec)
	}
	if !regexp.MustCompile(`^ship-caddy-dns:cloudflare-[0-9a-f]{12}$`).MatchString(spec.Image) {
		t.Fatalf("image tag = %q", spec.Image)
	}
	if again := CaddyDNSImageSpec("caddy:2.8.4-alpine", "cloudflare"); again != spec {
		t.Fatalf("spec is not deterministic: %+v vs %+v", again, spec)
	}
	for name, other := range map[string]CaddyImageSpec{
		"other base":     CaddyDNSImageSpec("caddy:2.9.0-alpine", "cloudflare"),
		"other provider": CaddyDNSImageSpec("caddy:2.8.4-alpine", "route53"),
	} {
		if other.Image == spec.Image {
			t.Fatalf("%s: tag %q did not change", name, other.Image)
		}
	}
}

func TestCaddyImage(t *testing.T) {
	wildcard := &config.Ingress{Domains: []string{"*.platform.com"}}
	tests := []struct {
		name      string
		cfg       *config.Config
		wantImage string
		wantBuild bool
	}{
		{name: "nil config", cfg: nil, wantImage: "caddy:2"},
		{name: "default", cfg: &config.Config{}, wantImage: "caddy:2"},
		{name: "configured image", cfg: &config.Config{Ingress: config.IngressConfig{Caddy: config.CaddyConfig{Image: "caddy:2.8.4"}}}, wantImage: "caddy:2.8.4"},
		{name: "dns provider without wildcard domains", cfg: &config.Config{
			Ingress:  config.IngressConfig{Caddy: config.CaddyConfig{DNSChallenge: config.DNSChallengeConfig{Provider: "cloudflare"}}},
			Services: map[string]config.Service{"web": {Ingress: &config.Ingress{Domains: []string{"platform.com"}}}},
		}, wantImage: "caddy:2"},
		{name: "dns challenge active", cfg: &config.Config{
			Ingress:  config.IngressConfig{Caddy: config.CaddyConfig{Image: "caddy:2.8.4", DNSChallenge: config.DNSChallengeConfig{Provider: "cloudflare"}}},
			Services: map[string]config.Service{"web": {Ingress: wildcard}},
		}, wantImage: CaddyDNSImageSpec("caddy:2.8.4", "cloudflare").Image, wantBuild: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := CaddyImage(tt.cfg)
			if spec.Image != tt.wantImage || (spec.Dockerfile != "") != tt.wantBuild {
				t.Fatalf("CaddyImage() = %+v, want image %q build %t", spec, tt.wantImage, tt.wantBuild)
			}
		})
	}
}
