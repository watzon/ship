package ingress

import (
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/scheduler"
)

func onDemandConfig(token string) *config.Config {
	on := true
	return &config.Config{
		Ingress: config.IngressConfig{Caddy: config.CaddyConfig{
			Email: "ops@platform.com",
			OnDemandTLS: config.OnDemandTLSConfig{Ask: config.OnDemandTLSAsk{
				Service:     "web",
				Path:        "/_fletch/tls/ask",
				TokenSecret: token,
			}},
		}},
		Services: map[string]config.Service{
			"web": {
				Ports:  []int{8080},
				Health: config.HealthCheck{HTTP: "/up"},
				Ingress: &config.Ingress{
					Domains:  []string{"Platform.com", "*.Platform.com", "admin.platform.com"},
					OnDemand: &on,
				},
			},
			"api": {
				Ports: []int{9000},
				Ingress: &config.Ingress{
					Domains:   []string{"api.example.com"},
					Redirects: []config.IngressRedirect{{From: []string{"www.example.com"}, To: "https://example.com"}},
				},
			},
		},
	}
}

var onDemandReplicas = []Replica{
	{Service: "web", Host: "10.0.0.2", Port: 8080},
	{Service: "web", Host: "10.0.0.1", Port: 8080},
	{Service: "api", Host: "10.0.0.3", Port: 9000},
}

const onDemandGlobal = `{
	email ops@platform.com
	on_demand_tls {
		ask http://127.0.0.1:5455/_fletch/tls/ask
	}
}

`

const onDemandAskSite = `http://127.0.0.1:5455 {
  bind 127.0.0.1
  reverse_proxy 10.0.0.1:8080 10.0.0.2:8080 {
    lb_policy round_robin
    header_up X-Ship-Ask-Token {env.SHIP_TLS_ASK_TOKEN}
    lb_try_duration 5s
    fail_duration 30s
    max_fails 1
    unhealthy_status 5xx
    health_uri /up
  }
}

`

const webProxyBody = `  encode zstd gzip
  handle /_ship/health {
    respond "ok" 200
  }
  reverse_proxy 10.0.0.1:8080 10.0.0.2:8080 {
    lb_policy round_robin
    lb_try_duration 5s
    fail_duration 30s
    max_fails 1
    unhealthy_status 5xx
    health_uri /up
  }
}

`

const askDeny = "  @ask path /_fletch/tls/ask /_fletch/tls/ask/*\n  respond @ask 404\n"
const onDemandTLSBlock = "  tls {\n    on_demand\n  }\n"

func TestOnDemandCaddyfileGolden(t *testing.T) {
	want := onDemandGlobal + onDemandAskSite +
		"api.example.com {\n" + askDeny + `  encode zstd gzip
  reverse_proxy 10.0.0.3:9000 {
    lb_policy round_robin
    lb_try_duration 5s
    fail_duration 30s
    max_fails 1
    unhealthy_status 5xx
  }
}

` +
		"Platform.com, admin.platform.com {\n" + askDeny + webProxyBody +
		"*.Platform.com {\n" + onDemandTLSBlock + askDeny + webProxyBody +
		"https:// {\n" + onDemandTLSBlock + askDeny + webProxyBody +
		"www.example.com {\n  redir https://example.com{uri} 308\n}\n"
	got := GenerateCaddyfileFromReplicas(onDemandConfig("SHIP_TLS_ASK_TOKEN"), onDemandReplicas)
	if got != want {
		t.Fatalf("caddyfile mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestOnDemandMaintenanceCaddyfileGolden(t *testing.T) {
	maintBody := "  encode zstd gzip\n  header Cache-Control \"no-store\"\n  respond \"down\" 503\n}\n\n"
	want := onDemandGlobal + onDemandAskSite +
		"api.example.com {\n" + askDeny + maintBody +
		"Platform.com, admin.platform.com {\n" + askDeny + maintBody +
		"*.Platform.com {\n" + onDemandTLSBlock + askDeny + maintBody +
		"https:// {\n" + onDemandTLSBlock + askDeny + strings.TrimSuffix(maintBody, "\n")
	got := GenerateMaintenanceCaddyfileFromReplicas(onDemandConfig("SHIP_TLS_ASK_TOKEN"), "down", onDemandReplicas)
	if got != want {
		t.Fatalf("maintenance caddyfile mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	withoutReplicas := GenerateMaintenanceCaddyfile(onDemandConfig("SHIP_TLS_ASK_TOKEN"), "down")
	if strings.Contains(withoutReplicas, "127.0.0.1:5455 {") || !strings.HasPrefix(withoutReplicas, onDemandGlobal) {
		t.Fatalf("maintenance without replicas must keep the global ask and omit the ask site:\n%s", withoutReplicas)
	}
}

func TestOnDemandAskSiteWithoutTokenSecret(t *testing.T) {
	got := GenerateCaddyfileFromReplicas(onDemandConfig(""), onDemandReplicas)
	want := strings.Replace(onDemandAskSite, "    header_up X-Ship-Ask-Token {env.SHIP_TLS_ASK_TOKEN}\n", "", 1)
	if !strings.Contains(got, want) {
		t.Fatalf("missing tokenless ask site:\n%s", got)
	}
	if strings.Contains(got, "X-Ship-Ask-Token") || strings.Contains(got, "{env.") {
		t.Fatalf("token header emitted without token_secret:\n%s", got)
	}
}

func TestOnDemandNeverEmitsDeprecatedRateLimits(t *testing.T) {
	cfg := onDemandConfig("SHIP_TLS_ASK_TOKEN")
	for name, file := range map[string]string{
		"proxy":       GenerateCaddyfileFromReplicas(cfg, onDemandReplicas),
		"maintenance": GenerateMaintenanceCaddyfileFromReplicas(cfg, "down", onDemandReplicas),
	} {
		for _, word := range []string{"interval", "burst"} {
			if strings.Contains(file, word) {
				t.Fatalf("%s: deprecated on_demand_tls %s emitted:\n%s", name, word, file)
			}
		}
	}
}

func TestOnDemandWithoutAskEmitsNoOnDemandSite(t *testing.T) {
	for name, ask := range map[string]config.OnDemandTLSAsk{
		"no ask":     {},
		"no path":    {Service: "web"},
		"no service": {Path: "/_fletch/tls/ask"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := onDemandConfig("")
			cfg.Ingress.Caddy.OnDemandTLS.Ask = ask
			for kind, file := range map[string]string{
				"proxy":       GenerateCaddyfileFromReplicas(cfg, onDemandReplicas),
				"maintenance": GenerateMaintenanceCaddyfileFromReplicas(cfg, "down", onDemandReplicas),
			} {
				for _, needle := range []string{"on_demand", "https:// {", "*.Platform.com", "127.0.0.1:5455", "@ask"} {
					if strings.Contains(file, needle) {
						t.Fatalf("%s: open on-demand config emitted (%q):\n%s", kind, needle, file)
					}
				}
				if !strings.Contains(file, "Platform.com, admin.platform.com {") {
					t.Fatalf("%s: exact domains must still be served:\n%s", kind, file)
				}
			}
		})
	}
}

func TestOnDemandCatchAllOnlyService(t *testing.T) {
	on := true
	cfg := &config.Config{
		Ingress: config.IngressConfig{Caddy: config.CaddyConfig{OnDemandTLS: config.OnDemandTLSConfig{Ask: config.OnDemandTLSAsk{Service: "web", Path: "/ask"}}}},
		Services: map[string]config.Service{
			"web":    {Pool: "web", Scale: 1, Ports: []int{3000}, Ingress: &config.Ingress{OnDemand: &on}},
			"worker": {Pool: "worker", Scale: 1},
		},
	}
	placements := []scheduler.Placement{
		{Service: "web", Replica: 1, Host: scheduler.Host{Name: "web-1", Pool: "web"}},
		{Service: "worker", Replica: 1, Host: scheduler.Host{Name: "worker-1", Pool: "worker"}},
	}
	hosts := HostsFor(cfg, nil, placements)
	if len(hosts) != 1 || hosts[0].Name != "web-1" {
		t.Fatalf("ingress hosts = %+v, want web-1", hosts)
	}
	file := GenerateCaddyfile(cfg, nil, placements)
	for _, needle := range []string{
		"{\n\ton_demand_tls {\n\t\task http://127.0.0.1:5455/ask\n\t}\n}\n\n",
		"http://127.0.0.1:5455 {\n  bind 127.0.0.1\n  reverse_proxy web:3000 {",
		"https:// {\n" + onDemandTLSBlock + "  @ask path /ask /ask/*\n  respond @ask 404\n  encode zstd gzip\n  reverse_proxy web:3000 {",
	} {
		if !strings.Contains(file, needle) {
			t.Fatalf("missing %q:\n%s", needle, file)
		}
	}
}

func TestOnDemandAskMatcherTrimsTrailingSlash(t *testing.T) {
	cfg := onDemandConfig("")
	cfg.Ingress.Caddy.OnDemandTLS.Ask.Path = "/_fletch/tls/ask/"
	file := GenerateCaddyfileFromReplicas(cfg, onDemandReplicas)
	if !strings.Contains(file, askDeny) {
		t.Fatalf("missing %q:\n%s", askDeny, file)
	}
}

func TestOnDemandAskServiceSeparateFromSiteService(t *testing.T) {
	cfg := onDemandConfig("")
	cfg.Ingress.Caddy.OnDemandTLS.Ask.Service = "tls-ask"
	cfg.Services["tls-ask"] = config.Service{Ports: []int{7000}}
	replicas := append(append([]Replica(nil), onDemandReplicas...),
		Replica{Service: "tls-ask", Host: "10.0.0.1", Port: 7000},
		Replica{Service: "tls-ask", Host: "10.0.0.2"},
	)
	file := GenerateCaddyfileFromReplicas(cfg, replicas)
	want := "http://127.0.0.1:5455 {\n  bind 127.0.0.1\n  reverse_proxy 10.0.0.1:7000 10.0.0.2:7000 {\n    lb_policy round_robin\n  }\n}\n\n"
	if !strings.Contains(file, want) {
		t.Fatalf("missing ask site for the ask service:\n%s", file)
	}
	if strings.Count(file, ":7000") != 2 {
		t.Fatalf("ask service must not get public sites:\n%s", file)
	}
	placed := ReplicasFromPlacements(cfg, []scheduler.Placement{
		{Service: "tls-ask", Replica: 1, Host: scheduler.Host{Name: "h1", Contact: "10.0.0.9"}},
	}, nil)
	if len(placed) != 1 || placed[0].Host != "10.0.0.9" || placed[0].Port != 7000 {
		t.Fatalf("ask service replicas = %+v", placed)
	}
}
