package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/ingress"
	"github.com/watzon/ship/internal/scheduler"
	"github.com/watzon/ship/internal/secrets"
)

func dnsChallengeDeployConfig() string {
	text := strings.Replace(rollingDeployConfig(), "environments:\n", `ingress:
  caddy:
    dns_challenge:
      provider: cloudflare
      env:
        CF_API_TOKEN: secret:CLOUDFLARE_API_TOKEN

environments:
`, 1)
	return text + "        - \"*.example.com\"\n"
}

func TestDeployDryRunShowsDNSChallengeImageBuild(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, config.DefaultConfigFile)
	if err := os.WriteFile(path, []byte(dnsChallengeDeployConfig()), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	installDeployHooks(t, panicDeployDocker{t: t}, func(host scheduler.Host) deployAgent {
		t.Fatalf("unexpected agent client for %s", host.Name)
		return nil
	})

	var out bytes.Buffer
	cmd := deployCmd(&options{configPath: path, dryRun: true})
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"production"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	image := ingress.CaddyDNSImageSpec(config.DefaultCaddyImage, "cloudflare").Image
	text := out.String()
	for _, needle := range []string{
		"caddy-image caddy: " + image + ": build caddy:2 with github.com/caddy-dns/cloudflare",
		"- build caddy image " + image + " on web-1 if missing (caddy:2 with github.com/caddy-dns/cloudflare)",
		"reload caddy on web-1 after validation",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("dry-run output missing %q:\n%s", needle, text)
		}
	}
	if strings.Contains(text, "CLOUDFLARE_API_TOKEN") {
		t.Fatalf("dry-run output names the provider secret:\n%s", text)
	}
}

func TestMaintenanceIngressActionBuildsDNSChallengeImage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, config.DefaultConfigFile)
	if err := os.WriteFile(path, []byte(dnsChallengeDeployConfig()), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _, err := cfg.ResolveEnvironment("production")
	if err != nil {
		t.Fatal(err)
	}
	caddyfile := ingress.GenerateMaintenanceCaddyfile(resolved, "down")
	if !strings.Contains(caddyfile, "*.example.com {\n  tls {\n    dns cloudflare {env.CF_API_TOKEN}\n  }\n") {
		t.Fatalf("maintenance caddyfile must keep DNS-01 for wildcards:\n%s", caddyfile)
	}
	action := maintenanceIngressAction(resolved, "production", dir, caddyfile, []scheduler.Host{{Name: "web-1"}})
	want := ingress.CaddyDNSImageSpec(config.DefaultCaddyImage, "cloudflare")
	if action.CaddyImage != want.Image || action.CaddyDockerfile != want.Dockerfile {
		t.Fatalf("maintenance caddy image = %q dockerfile %q, want %+v", action.CaddyImage, action.CaddyDockerfile, want)
	}
	if action.CaddyEnvFile != secrets.RemoteEnvFilePath("production", secrets.CaddyScope) {
		t.Fatalf("maintenance caddy env file = %q", action.CaddyEnvFile)
	}
}
