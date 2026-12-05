package ingress

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/watzon/ship/internal/config"
)

const (
	// CaddyDNSImageRepository is the local repository of Caddy images that
	// Ship builds on ingress hosts with a caddy-dns module.
	CaddyDNSImageRepository   = "ship-caddy-dns"
	caddyDNSModulePrefix      = "github.com/caddy-dns/"
	fallbackCaddyBuilderImage = "caddy:2-builder"
	caddyDNSImageHashLength   = 12
)

// CaddyImageSpec is the image the managed Caddy container runs. Dockerfile
// is set when Ship builds Image on the ingress host instead of pulling it.
type CaddyImageSpec struct {
	Image      string
	BaseImage  string
	Module     string
	Dockerfile string
}

// CaddyImage returns the Caddy image for cfg: ingress.caddy.image, or a build
// of it with the DNS provider module when dns_challenge is active.
func CaddyImage(cfg *config.Config) CaddyImageSpec {
	base := config.DefaultCaddyImage
	if cfg != nil && strings.TrimSpace(cfg.Ingress.Caddy.Image) != "" {
		base = strings.TrimSpace(cfg.Ingress.Caddy.Image)
	}
	dns, active := cfg.ActiveDNSChallenge()
	if !active {
		return CaddyImageSpec{Image: base, BaseImage: base}
	}
	return CaddyDNSImageSpec(base, dns.Provider)
}

// CaddyDNSImageSpec describes a two-stage build that adds the caddy-dns
// provider module to baseImage with xcaddy. The tag hashes the Dockerfile,
// so a host rebuilds only when the base image, builder, or module changes.
func CaddyDNSImageSpec(baseImage, provider string) CaddyImageSpec {
	module := caddyDNSModulePrefix + provider
	dockerfile := fmt.Sprintf("FROM %s AS builder\nRUN xcaddy build --with %s\n\nFROM %s\nCOPY --from=builder /usr/bin/caddy /usr/bin/caddy\n",
		CaddyBuilderImage(baseImage), module, baseImage)
	sum := sha256.Sum256([]byte(dockerfile))
	return CaddyImageSpec{
		Image:      fmt.Sprintf("%s:%s-%s", CaddyDNSImageRepository, provider, hex.EncodeToString(sum[:])[:caddyDNSImageHashLength]),
		BaseImage:  baseImage,
		Module:     module,
		Dockerfile: dockerfile,
	}
}

var caddyVersionTag = regexp.MustCompile(`^(\d+(?:\.\d+){0,2})(-alpine)?$`)

// CaddyBuilderImage returns the official builder image that matches an
// official Caddy image tag, such as caddy:2.8.4-alpine ->
// caddy:2.8.4-builder-alpine. Any other image, including digests and
// non-version tags, gets caddy:2-builder.
func CaddyBuilderImage(baseImage string) string {
	if strings.Contains(baseImage, "@") {
		return fallbackCaddyBuilderImage
	}
	repo, tag := baseImage, ""
	if i := strings.LastIndex(baseImage, ":"); i > strings.LastIndex(baseImage, "/") {
		repo, tag = baseImage[:i], baseImage[i+1:]
	}
	switch repo {
	case "caddy", "library/caddy", "docker.io/caddy", "docker.io/library/caddy", "index.docker.io/library/caddy":
	default:
		return fallbackCaddyBuilderImage
	}
	m := caddyVersionTag.FindStringSubmatch(tag)
	if m == nil {
		return fallbackCaddyBuilderImage
	}
	return repo + ":" + m[1] + "-builder" + m[2]
}
