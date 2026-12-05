package ingress

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/watzon/ship/internal/agent"
)

// dnsBuildFakeToken passes the cloudflare module's token format check; it is
// never sent to Cloudflare because caddy validate does not issue certificates.
const dnsBuildFakeToken = "ShipIntegrationFakeToken0123456789abcdef"

// TestCaddyDNSImageBuildIntegration builds the DNS-01 Caddy image through the
// agent's ensure_image RPC with real Docker, then validates Ship's generated
// tls { dns cloudflare {env.CF_API_TOKEN} } Caddyfile inside it.
func TestCaddyDNSImageBuildIntegration(t *testing.T) {
	if os.Getenv("SHIP_CADDY_DNS_BUILD_INTEGRATION") != "1" {
		t.Skip("set SHIP_CADDY_DNS_BUILD_INTEGRATION=1 to build a caddy-dns image with Docker")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("docker is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	d := &dockerHarness{t: t, ctx: ctx, prefix: "ship-dns-build-" + randomSuffix(t)}

	spec := CaddyDNSImageSpec("caddy:2", "cloudflare")
	if spec.Dockerfile == "" || !strings.HasPrefix(spec.Image, "ship-caddy-dns:cloudflare-") {
		t.Fatalf("spec = %+v", spec)
	}
	// A test tag keeps a real cached image of the same spec untouched.
	image := "ship-caddy-dns-it:cloudflare-" + randomSuffix(t)
	t.Cleanup(func() { d.cleanup("image", "rm", "-f", image) })

	server := agent.NewServer()
	server.StateDir = t.TempDir()
	ensure := func() agent.EnsureImageResult {
		t.Helper()
		params, err := json.Marshal(agent.EnsureImageParams{Image: image, Dockerfile: spec.Dockerfile, TimeoutSeconds: 15 * 60})
		if err != nil {
			t.Fatal(err)
		}
		resp := server.Handle(ctx, agent.Request{ID: "build", Method: "ensure_image", Params: params})
		if !resp.OK {
			t.Fatalf("ensure_image: %s (%s)\n%s", resp.Error, resp.ErrorCode, resp.Result)
		}
		var result agent.EnsureImageResult
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	start := time.Now()
	if first := ensure(); !first.Built {
		t.Fatalf("first ensure_image did not build: %+v", first)
	}
	t.Logf("built %s from %s in %s", image, CaddyBuilderImage("caddy:2"), time.Since(start).Round(time.Second))
	if second := ensure(); second.Built {
		t.Fatalf("second ensure_image rebuilt a cached image: %+v", second)
	}

	modules := d.run("run", "--rm", image, "caddy", "list-modules")
	if !strings.Contains(modules, "dns.providers.cloudflare") {
		t.Fatalf("built caddy lacks dns.providers.cloudflare:\n%s", modules)
	}

	caddyfile := GenerateCaddyfileFromReplicas(dnsConfig("cloudflare", map[string]string{"CF_API_TOKEN": "secret:CLOUDFLARE_API_TOKEN"}), dnsReplicas)
	if !strings.Contains(caddyfile, "    dns cloudflare {env.CF_API_TOKEN}\n") {
		t.Fatalf("generated caddyfile has no dns directive:\n%s", caddyfile)
	}
	dir := t.TempDir()
	caddyfilePath := writeFile(t, dir, "Caddyfile", caddyfile)
	envFile := writeFile(t, dir, "ingress-caddy.env", "CF_API_TOKEN="+dnsBuildFakeToken+"\n")
	validate := func(image string, extra ...string) (string, error) {
		args := append([]string{"run", "--rm", "-v", caddyfilePath + ":/etc/caddy/Caddyfile:ro"}, extra...)
		args = append(args, image, "caddy", "validate", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile")
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		return string(out), err
	}
	if out, err := validate(image, "--env-file", envFile); err != nil {
		t.Fatalf("caddy validate in the built image failed: %v\n%s\n%s", err, out, caddyfile)
	}
	if out, err := validate(image); err == nil {
		t.Fatalf("caddy validate passed without CF_API_TOKEN; Ship would not need to pass the env file to validate:\n%s", out)
	} else {
		t.Logf("validate without the env file fails as expected: %s", lastLine(out))
	}
	if out, err := validate("caddy:2", "--env-file", envFile); err == nil || !strings.Contains(out, "dns.providers.cloudflare") {
		t.Fatalf("stock caddy:2 must reject the dns directive: err=%v\n%s", err, out)
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
