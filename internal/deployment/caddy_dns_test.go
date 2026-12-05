package deployment

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/agent"
	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/ingress"
	"github.com/watzon/ship/internal/scheduler"
	"github.com/watzon/ship/internal/secrets"
)

func dnsChallengeTestConfig(domains ...string) *config.Config {
	cfg := testConfig()
	web := cfg.Services["web"]
	web.Ingress = &config.Ingress{Domains: domains}
	cfg.Services["web"] = web
	cfg.Ingress.Caddy.Image = "caddy:2.8.4"
	cfg.Ingress.Caddy.DNSChallenge = config.DNSChallengeConfig{
		Provider: "cloudflare",
		Env:      map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"},
	}
	return cfg
}

func TestBuildActionsUsesDNSChallengeCaddyImage(t *testing.T) {
	action := ingressActionFor(t, dnsChallengeTestConfig("example.com", "*.example.com"))
	want := ingress.CaddyDNSImageSpec("caddy:2.8.4", "cloudflare")
	if action.CaddyImage != want.Image || action.CaddyDockerfile != want.Dockerfile {
		t.Fatalf("caddy image = %q dockerfile %q, want %+v", action.CaddyImage, action.CaddyDockerfile, want)
	}
	if wantEnv := secrets.RemoteEnvFilePath("production", secrets.CaddyScope); action.CaddyEnvFile != wantEnv {
		t.Fatalf("caddy env file = %q, want %q", action.CaddyEnvFile, wantEnv)
	}
	if !strings.Contains(action.IngressConfig, "dns cloudflare {env.CF_API_TOKEN}") {
		t.Fatalf("caddyfile missing dns directive:\n%s", action.IngressConfig)
	}

	inactive := ingressActionFor(t, dnsChallengeTestConfig("example.com"))
	if inactive.CaddyImage != "caddy:2.8.4" || inactive.CaddyDockerfile != "" || inactive.CaddyEnvFile != "" {
		t.Fatalf("no wildcard domains: image %q dockerfile %q env file %q", inactive.CaddyImage, inactive.CaddyDockerfile, inactive.CaddyEnvFile)
	}
}

type dnsImageAgent struct {
	calls        []string
	ensure       []agent.EnsureImageParams
	validateArgs []string
	runImage     string
	unknown      bool
}

func (f *dnsImageAgent) Call(ctx context.Context, method string, params any, out any) error {
	f.calls = append(f.calls, method)
	switch method {
	case "ensure_image":
		if f.unknown {
			return agent.RemoteError{Code: agent.ErrorUnknownMethod, Message: `unknown method "ensure_image"`}
		}
		f.ensure = append(f.ensure, params.(agent.EnsureImageParams))
	case "run_oneoff_container":
		p := params.(agent.RunOneOffContainerParams)
		f.validateArgs = p.Args
		if p.Image != f.expectedImage() {
			f.calls = append(f.calls, "validate-image:"+p.Image)
		}
	case "run_container":
		f.runImage = params.(agent.RunContainerParams).Image
	case "docker_inspect":
		if result, ok := out.(*agent.DockerInspectResult); ok {
			result.Inspect = json.RawMessage(`[{"State":{"Running":true}}]`)
		}
	}
	return nil
}

func (f *dnsImageAgent) expectedImage() string {
	if len(f.ensure) == 0 {
		return ""
	}
	return f.ensure[0].Image
}

func dnsIngressAction(t *testing.T, image, dockerfile string) Action {
	return Action{
		Kind:            ActionIngress,
		IngressPath:     filepath.Join(t.TempDir(), "production.Caddyfile"),
		IngressConfig:   "*.example.com {\n  tls {\n    dns cloudflare {env.CF_API_TOKEN}\n  }\n  reverse_proxy web:3000\n}\n",
		IngressHosts:    []scheduler.Host{{Name: "ingress-1"}},
		CaddyImage:      image,
		CaddyDockerfile: dockerfile,
		CaddyEnvFile:    secrets.RemoteEnvFilePath("production", secrets.CaddyScope),
	}
}

func TestCaddyDNSImageIsEnsuredBeforeValidateAndRun(t *testing.T) {
	spec := ingress.CaddyDNSImageSpec("caddy:2", "cloudflare")
	fake := &dnsImageAgent{}
	action := dnsIngressAction(t, spec.Image, spec.Dockerfile)
	if err := ExecuteActions(context.Background(), []Action{action}, func(scheduler.Host) Agent { return fake }, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.ensure) != 1 || fake.ensure[0].Image != spec.Image || fake.ensure[0].Dockerfile != spec.Dockerfile {
		t.Fatalf("ensure_image calls = %+v", fake.ensure)
	}
	order := strings.Join(fake.calls, ",")
	if !strings.Contains(order, "ensure_image,run_oneoff_container,run_container") {
		t.Fatalf("calls = %s, want ensure_image before validate and run", order)
	}
	if fake.runImage != spec.Image || strings.Contains(order, "validate-image:") {
		t.Fatalf("validate and run must use %s; run image %q, calls %s", spec.Image, fake.runImage, order)
	}
	if args := strings.Join(fake.validateArgs, " "); !strings.Contains(args, "--env-file "+action.CaddyEnvFile) {
		t.Fatalf("validate args %q missing the env file: DNS providers check credentials while loading", args)
	}
}

func TestStockCaddyImageIsNotBuilt(t *testing.T) {
	fake := &dnsImageAgent{}
	if err := ExecuteActions(context.Background(), []Action{dnsIngressAction(t, "caddy:2", "")}, func(scheduler.Host) Agent { return fake }, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.ensure) != 0 || strings.Contains(strings.Join(fake.calls, ","), "ensure_image") {
		t.Fatalf("stock image must not be built: %v", fake.calls)
	}
}

func TestCaddyDNSImageOnOldAgentAsksForUpgrade(t *testing.T) {
	spec := ingress.CaddyDNSImageSpec("caddy:2", "cloudflare")
	fake := &dnsImageAgent{unknown: true}
	err := ExecuteActions(context.Background(), []Action{dnsIngressAction(t, spec.Image, spec.Dockerfile)}, func(scheduler.Host) Agent { return fake }, nil)
	if err == nil || !strings.Contains(err.Error(), "ship agent upgrade") || !strings.Contains(err.Error(), "ingress-1") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(strings.Join(fake.calls, ","), "run_container") {
		t.Fatalf("caddy started without its image: %v", fake.calls)
	}
}
