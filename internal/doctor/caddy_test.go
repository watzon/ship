package doctor

import (
	"context"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

const caddyDataInspect = `docker inspect --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' ship_example_production_caddy`

func runCaddyDoctor(t *testing.T, cfg *config.Config, configPath string, remote *fakeRemote) Report {
	t.Helper()
	t.Setenv("HCLOUD_TOKEN", "token")
	return Run(context.Background(), cfg, Options{
		ConfigPath:   configPath,
		Docker:       fakeDocker{},
		SSHAvailable: func(context.Context) error { return nil },
		Remote:       remote,
	})
}

func TestDoctorWarnsWhenCaddyDataVolumeChanged(t *testing.T) {
	cfg, configPath := testConfig(t, []string{"web.example.com"})
	cfg.Ingress.Caddy.DataVolume = "new-caddy-data"
	remote := &fakeRemote{outputs: map[string]string{"uname -s": "Linux\n", caddyDataInspect: "ship_example_production_caddy_data\n"}}
	report := runCaddyDoctor(t, cfg, configPath, remote)
	check := assertCheck(t, report, "remote:production/web.example.com caddy data volume", StatusWarn, `caddy stores certificates in volume "ship_example_production_caddy_data", but ingress.caddy.data_volume now resolves to "new-caddy-data"`)
	if !strings.Contains(check.Message, "ACME rate limits") {
		t.Fatalf("warning must explain the cost: %q", check.Message)
	}
}

func TestDoctorPassesWhenCaddyDataVolumeUnchanged(t *testing.T) {
	cfg, configPath := testConfig(t, []string{"web.example.com"})
	remote := &fakeRemote{outputs: map[string]string{"uname -s": "Linux\n", caddyDataInspect: "ship_example_production_caddy_data\n"}}
	report := runCaddyDoctor(t, cfg, configPath, remote)
	assertCheck(t, report, "remote:production/web.example.com caddy data volume", StatusPass, "ship_example_production_caddy_data")
}

func TestDoctorSkipsCaddyDataVolumeWithoutCaddy(t *testing.T) {
	cfg, configPath := testConfig(t, []string{"web.example.com"})
	report := runCaddyDoctor(t, cfg, configPath, &fakeRemote{outputs: map[string]string{"uname -s": "Linux\n"}})
	for _, check := range report.Checks {
		if strings.Contains(check.Name, "caddy data volume") {
			t.Fatalf("unexpected check without a caddy container: %+v", check)
		}
	}
}

func TestDoctorExplainsOnDemandTLS(t *testing.T) {
	on := true
	cfg, configPath := testConfig(t, []string{"web.example.com"})
	web := cfg.Services["web"]
	web.Ports = []int{8080}
	web.Ingress = &config.Ingress{OnDemand: &on}
	cfg.Services["web"] = web
	cfg.Ingress.Caddy.OnDemandTLS.Ask = config.OnDemandTLSAsk{Service: "web", Path: "/_fletch/tls/ask"}
	report := runCaddyDoctor(t, cfg, configPath, &fakeRemote{outputs: map[string]string{"uname -s": "Linux\n"}})
	check := assertCheck(t, report, "ingress:production on-demand tls", StatusPass, "single ingress host because several hosts would need shared certificate storage, which Ship does not support yet")
	if !strings.Contains(check.Message, "no ask.token_secret is set") {
		t.Fatalf("missing token note: %q", check.Message)
	}
}
