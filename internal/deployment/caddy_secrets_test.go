package deployment

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/scheduler"
	"github.com/watzon/ship/internal/secrets"
)

func onDemandTestConfig(token string) *config.Config {
	on := true
	cfg := testConfig()
	web := cfg.Services["web"]
	web.Ingress = &config.Ingress{Domains: []string{"example.com", "*.example.com"}, OnDemand: &on}
	cfg.Services["web"] = web
	cfg.Ingress.Caddy.OnDemandTLS.Ask = config.OnDemandTLSAsk{Service: "web", Path: "/_fletch/tls/ask", TokenSecret: token}
	return cfg
}

func ingressActionFor(t *testing.T, cfg *config.Config) Action {
	t.Helper()
	actions, err := BuildActions(PlanInput{
		Config:      cfg,
		Environment: cfg.Environments["production"],
		EnvName:     "production",
		ReleaseID:   "new",
		Images:      map[string]string{"web": "example/web@sha256:111"},
		StateDir:    t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range actions {
		if action.Kind == ActionIngress {
			return action
		}
	}
	t.Fatalf("missing ingress action: %+v", actions)
	return Action{}
}

func TestBuildActionsPassesCaddyAskTokenByEnvFile(t *testing.T) {
	action := ingressActionFor(t, onDemandTestConfig("SHIP_TLS_ASK_TOKEN"))
	if want := secrets.RemoteEnvFilePath("production", secrets.CaddyScope); action.CaddyEnvFile != want {
		t.Fatalf("caddy env file = %q, want %q", action.CaddyEnvFile, want)
	}
	if !strings.Contains(action.IngressConfig, "header_up X-Ship-Ask-Token {env.SHIP_TLS_ASK_TOKEN}") {
		t.Fatalf("ask site must read the token from Caddy's environment:\n%s", action.IngressConfig)
	}

	without := ingressActionFor(t, onDemandTestConfig(""))
	if without.CaddyEnvFile != "" {
		t.Fatalf("caddy env file without token_secret = %q", without.CaddyEnvFile)
	}
	legacy := ingressActionFor(t, testConfig())
	if legacy.CaddyEnvFile != "" {
		t.Fatalf("caddy env file for a config without on-demand TLS = %q", legacy.CaddyEnvFile)
	}
}

func TestCaddyContainerLoadsSecretEnvFile(t *testing.T) {
	envFile := secrets.RemoteEnvFilePath("production", secrets.CaddyScope)
	run := func(envFile string) []string {
		t.Helper()
		ingressAgent := &ingressAgent{host: "ingress-1"}
		action := Action{
			Kind:          ActionIngress,
			IngressPath:   filepath.Join(t.TempDir(), "production.Caddyfile"),
			IngressConfig: "example.com {\n  reverse_proxy web:3000\n}\n",
			IngressHosts:  []scheduler.Host{{Name: "ingress-1"}},
			CaddyEnvFile:  envFile,
		}
		if err := ExecuteActions(context.Background(), []Action{action}, func(scheduler.Host) Agent { return ingressAgent }, nil); err != nil {
			t.Fatal(err)
		}
		if len(ingressAgent.runs) != 1 {
			t.Fatalf("runs = %#v", ingressAgent.runs)
		}
		return ingressAgent.runs[0].Args
	}
	args := strings.Join(run(envFile), " ")
	if !strings.Contains(args, "--env-file "+envFile) {
		t.Fatalf("caddy run args %q missing --env-file %s", args, envFile)
	}
	if strings.Contains(args, "-e ") || strings.Contains(args, "SHIP_TLS_ASK_TOKEN") {
		t.Fatalf("caddy run args must not carry secret names or values: %q", args)
	}
	if args := strings.Join(run(""), " "); strings.Contains(args, "--env-file") {
		t.Fatalf("caddy run args without secrets = %q", args)
	}
}
