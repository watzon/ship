package ingress

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/watzon/ship/internal/config"
)

const (
	onDemandCaddyImage   = "caddy:2"
	onDemandPebbleImage  = "ghcr.io/letsencrypt/pebble:latest"
	onDemandChallImage   = "ghcr.io/letsencrypt/pebble-challtestsrv:latest"
	onDemandAskToken     = "integration-ask-token"
	onDemandAskPath      = "/_fletch/tls/ask"
	onDemandApprovedHost = "approved.test"
	onDemandWildcardHost = "shop.platform.test"
	onDemandDeniedHost   = "denied.test"
)

// TestCaddyOnDemandTLSIntegration runs Ship's generated Caddyfile in the
// stock Caddy image against Pebble. Caddy must ask the app through the
// loopback ask site, with the token from its env file, before ordering a
// certificate.
func TestCaddyOnDemandTLSIntegration(t *testing.T) {
	if os.Getenv("SHIP_CADDY_ONDEMAND_INTEGRATION") != "1" {
		t.Skip("set SHIP_CADDY_ONDEMAND_INTEGRATION=1 to run the Pebble on-demand TLS integration test")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("docker is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	d := &dockerHarness{t: t, ctx: ctx, prefix: "ship-ondemand-" + randomSuffix(t)}
	dir := t.TempDir()

	network := d.prefix
	d.run("network", "create", network)
	t.Cleanup(func() { d.cleanup("network", "rm", network) })

	pebbleCA := filepath.Join(dir, "pebble.minica.pem")
	created := strings.TrimSpace(d.run("create", onDemandPebbleImage))
	d.run("cp", created+":/test/certs/pebble.minica.pem", pebbleCA)
	d.run("rm", created)

	stubFile := writeFile(t, dir, "stub.Caddyfile", fmt.Sprintf(`{
	admin off
}

:8080 {
	@ask path %s
	handle @ask {
		@approved {
			query domain=%s domain=%s
			header X-Ship-Ask-Token %s
		}
		respond @approved 200
		respond 403
	}
	respond "app ok" 200
}
`, onDemandAskPath, onDemandApprovedHost, onDemandWildcardHost, onDemandAskToken))
	stub := d.container("stub", "--network-alias", "ask-stub",
		"-v", stubFile+":/etc/caddy/Caddyfile:ro",
		onDemandCaddyImage, "caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile")
	_ = stub

	on := true
	cfg := &config.Config{
		Ingress: config.IngressConfig{Caddy: config.CaddyConfig{
			Email: "ops@platform.test",
			OnDemandTLS: config.OnDemandTLSConfig{Ask: config.OnDemandTLSAsk{
				Service: "web", Path: onDemandAskPath, TokenSecret: "SHIP_TLS_ASK_TOKEN",
			}},
		}},
		Services: map[string]config.Service{
			"web": {Ports: []int{8080}, Ingress: &config.Ingress{Domains: []string{"*.platform.test"}, OnDemand: &on}},
		},
	}
	caddyfile := GenerateCaddyfileFromReplicas(cfg, []Replica{{Service: "web", Host: "ask-stub", Port: 8080}})
	if strings.Contains(caddyfile, onDemandAskToken) {
		t.Fatalf("token value leaked into the Caddyfile:\n%s", caddyfile)
	}
	// Point Caddy at Pebble instead of Let's Encrypt; everything else is
	// exactly what Ship generates.
	testCaddyfile := strings.Replace(caddyfile, "{\n", "{\n\tacme_ca https://pebble:14000/dir\n\tacme_ca_root /pebble/pebble.minica.pem\n", 1)
	shipFile := writeFile(t, dir, "Caddyfile", testCaddyfile)
	envFile := writeFile(t, dir, "caddy.env", "SHIP_TLS_ASK_TOKEN="+onDemandAskToken+"\n")
	caddy := d.container("caddy",
		"--env-file", envFile,
		"-p", "127.0.0.1::443",
		"-v", shipFile+":/etc/caddy/Caddyfile:ro",
		"-v", pebbleCA+":/pebble/pebble.minica.pem:ro",
		onDemandCaddyImage, "caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile")
	caddyIP := d.ip(caddy)

	chall := d.container("chall", onDemandChallImage,
		"-defaultIPv4", caddyIP, "-defaultIPv6", "",
		"-http01", "", "-https01", "", "-tlsalpn01", "", "-doh", "")
	pebbleConfig := writeFile(t, dir, "pebble.json", `{
  "pebble": {
    "listenAddress": "0.0.0.0:14000",
    "managementListenAddress": "0.0.0.0:15000",
    "certificate": "/test/certs/localhost/cert.pem",
    "privateKey": "/test/certs/localhost/key.pem",
    "httpPort": 80,
    "tlsPort": 443,
    "ocspResponderURL": "",
    "externalAccountBindingRequired": false
  }
}
`)
	pebble := d.container("pebble", "--network-alias", "pebble",
		"-e", "PEBBLE_VA_NOSLEEP=1", "-e", "PEBBLE_WFE_NONCEREJECT=0",
		"-p", "127.0.0.1::15000",
		"-v", pebbleConfig+":/ship/pebble.json:ro",
		onDemandPebbleImage, "-config", "/ship/pebble.json", "-dnsserver", d.ip(chall)+":8053")

	httpsAddr := d.hostPort(caddy, "443/tcp")
	roots := pebbleRoots(t, ctx, pebbleCA, d.hostPort(pebble, "15000/tcp"))

	t.Run("approved hosts get a Pebble certificate", func(t *testing.T) {
		for _, host := range []string{onDemandApprovedHost, onDemandWildcardHost} {
			state, err := handshake(ctx, httpsAddr, host, 90*time.Second)
			if err != nil {
				t.Fatalf("%s: %v\ncaddy logs:\n%s", host, err, d.logs(caddy))
			}
			leaf := state.PeerCertificates[0]
			intermediates := x509.NewCertPool()
			for _, cert := range state.PeerCertificates[1:] {
				intermediates.AddCert(cert)
			}
			if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates}); err != nil {
				t.Fatalf("%s: certificate does not chain to Pebble: %v", host, err)
			}
			body, status := get(t, httpsAddr, host, "/", roots)
			if status != http.StatusOK || body != "app ok" {
				t.Fatalf("%s: GET / = %d %q", host, status, body)
			}
		}
	})

	t.Run("unapproved host gets no certificate", func(t *testing.T) {
		if _, err := handshake(ctx, httpsAddr, onDemandDeniedHost, 10*time.Second); err == nil {
			t.Fatalf("handshake for %s succeeded", onDemandDeniedHost)
		}
		pebbleLogs := d.logs(pebble)
		if !strings.Contains(pebbleLogs, onDemandApprovedHost) {
			t.Fatalf("pebble logs never mention the approved host; cannot prove the denial:\n%s", pebbleLogs)
		}
		if strings.Contains(pebbleLogs, onDemandDeniedHost) {
			t.Fatalf("pebble saw an ACME request for %s:\n%s", onDemandDeniedHost, pebbleLogs)
		}
	})

	t.Run("ask path is not reachable from the public port", func(t *testing.T) {
		for _, path := range []string{onDemandAskPath, onDemandAskPath + "/", onDemandAskPath + "/x"} {
			body, status := get(t, httpsAddr, onDemandApprovedHost, path+"?domain="+onDemandDeniedHost, roots)
			if status != http.StatusNotFound {
				t.Fatalf("GET %s = %d %q, want 404", path, status, body)
			}
		}
	})
}

type dockerHarness struct {
	t      *testing.T
	ctx    context.Context
	prefix string
}

func (d *dockerHarness) run(args ...string) string {
	d.t.Helper()
	out, err := exec.CommandContext(d.ctx, "docker", args...).CombinedOutput()
	if err != nil {
		d.t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func (d *dockerHarness) cleanup(args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
		d.t.Logf("cleanup docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func (d *dockerHarness) container(role string, args ...string) string {
	d.t.Helper()
	name := d.prefix + "-" + role
	d.run(append([]string{"run", "-d", "--name", name, "--network", d.prefix}, args...)...)
	d.t.Cleanup(func() { d.cleanup("rm", "-f", "-v", name) })
	return name
}

func (d *dockerHarness) ip(name string) string {
	d.t.Helper()
	ip := strings.TrimSpace(d.run("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name))
	if net.ParseIP(ip) == nil {
		d.t.Fatalf("container %s has no IP: %q", name, ip)
	}
	return ip
}

func (d *dockerHarness) hostPort(name, port string) string {
	d.t.Helper()
	for _, line := range strings.Split(d.run("port", name, port), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "127.0.0.1:") {
			return line
		}
	}
	d.t.Fatalf("container %s publishes no %s on 127.0.0.1", name, port)
	return ""
}

func (d *dockerHarness) logs(name string) string {
	out, _ := exec.CommandContext(d.ctx, "docker", "logs", name).CombinedOutput()
	return string(out)
}

func randomSuffix(t *testing.T) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// pebbleRoots fetches the root that Pebble generated at startup.
func pebbleRoots(t *testing.T, ctx context.Context, minicaPath, managementAddr string) *x509.CertPool {
	t.Helper()
	minica, err := os.ReadFile(minicaPath)
	if err != nil {
		t.Fatal(err)
	}
	trust := x509.NewCertPool()
	trust.AppendCertsFromPEM(minica)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: trust, ServerName: "localhost"},
	}}
	var lastErr error
	for ctx.Err() == nil {
		resp, err := client.Get("https://" + managementAddr + "/roots/0")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			roots := x509.NewCertPool()
			if resp.StatusCode == http.StatusOK && roots.AppendCertsFromPEM(body) {
				return roots
			}
			err = fmt.Errorf("status %d", resp.StatusCode)
		}
		lastErr = err
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("pebble roots: %v", lastErr)
	return nil
}

// handshake retries until Caddy finishes the on-demand order or the timeout
// passes; it does not verify the chain.
func handshake(ctx context.Context, addr, serverName string, timeout time.Duration) (tls.ConnectionState, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) && ctx.Err() == nil {
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: serverName, InsecureSkipVerify: true})
		if err == nil {
			state := conn.ConnectionState()
			conn.Close()
			return state, nil
		}
		lastErr = err
		time.Sleep(time.Second)
	}
	return tls.ConnectionState{}, lastErr
}

func get(t *testing.T, addr, host, path string, roots *x509.CertPool) (string, int) {
	t.Helper()
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: host},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
	resp, err := client.Get("https://" + host + path)
	if err != nil {
		t.Fatalf("GET https://%s%s: %v", host, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body), resp.StatusCode
}
