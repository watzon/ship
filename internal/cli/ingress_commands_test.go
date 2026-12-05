package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/scheduler"
	"github.com/watzon/ship/internal/state"
)

const ingressDNSOnDemandConfig = `project: demo
registry: ghcr.io/acme/demo

ingress:
  caddy:
    on_demand_tls:
      ask:
        service: web
        path: /_fletch/tls/ask

environments:
  production:
    provider:
      hetzner:
        location: ash
        server_type: cpx31
        image: ubuntu-24.04
        ssh_allowed_cidrs: [0.0.0.0/0]
PRIMARY_IP
    hosts:
      pools:
        web:
          count: 1

services:
  web:
    image:
      ref: ghcr.io/acme/demo:web
    pool: web
    scale: 1
    ports: [8080]
    ingress:
      on_demand: true
      domains:
        - Platform.Example.com
        - "*.platform.example.com"
      redirects:
        - from: [www.Platform.Example.com.]
          to: https://platform.example.com
`

const ingressDNSStaticConfig = `project: demo
registry: ghcr.io/acme/demo

environments:
  production:
    provider:
      hetzner:
        location: ash
        server_type: cpx31
        image: ubuntu-24.04
        ssh_allowed_cidrs: [0.0.0.0/0]
    hosts:
      pools:
        web:
          count: 2
        ingress:
          count: 2

services:
  web:
    image:
      ref: ghcr.io/acme/demo:web
    pool: web
    scale: 2
    ports: [8080]
    ingress:
      domains: [app.example.com]
  admin:
    image:
      ref: ghcr.io/acme/demo:admin
    pool: web
    scale: 1
    ports: [8081]
    ingress:
      domains: [admin.example.com]
`

func writeIngressDNSFixture(t *testing.T, configText string, facts []state.HostFact) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, config.DefaultConfigFile)
	if err := os.WriteFile(path, []byte(configText), 0o644); err != nil {
		t.Fatal(err)
	}
	if facts != nil {
		store := state.NewStore(filepath.Join(dir, config.LocalStateDir))
		if err := store.SaveHostFacts("production", facts); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func runIngressDNS(t *testing.T, path string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := ingressCmd(&options{configPath: path})
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"dns", "production"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func recordStrings(records []ingressDNSRecord) []string {
	out := make([]string, 0, len(records))
	for _, record := range records {
		line := record.Name + " " + record.Type + " " + record.Value + " " + record.Kind
		if record.Optional {
			line += " optional"
		}
		out = append(out, line)
	}
	return out
}

func TestIngressDNSOnDemandJSON(t *testing.T) {
	path := writeIngressDNSFixture(t, strings.Replace(ingressDNSOnDemandConfig, "PRIMARY_IP\n", "", 1), []state.HostFact{{
		Name: "web-1", Pool: "web", User: "root", Provider: "hetzner",
		PublicAddress: "203.0.113.50", IPv4: "203.0.113.50", IPv6: "2001:DB8:0:1::/64",
	}})
	out, err := runIngressDNS(t, path, "--json", "--cname-target", "sites.platform.example.com")
	if err != nil {
		t.Fatal(err)
	}
	var view ingressDNSView
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatalf("invalid json %q: %v", out, err)
	}
	if len(view.Hosts) != 1 || view.Hosts[0].IPv4 != "203.0.113.50" || view.Hosts[0].IPv6 != "2001:db8:0:1::1" || view.Hosts[0].IPv6Network != "2001:DB8:0:1::/64" || view.Hosts[0].StaticIPv4 {
		t.Fatalf("hosts = %+v", view.Hosts)
	}
	wantRecords := []string{
		"Platform.Example.com A 203.0.113.50 domain",
		"Platform.Example.com AAAA 2001:db8:0:1::1 domain optional",
		"*.platform.example.com A 203.0.113.50 wildcard",
		"*.platform.example.com AAAA 2001:db8:0:1::1 wildcard optional",
		"www.Platform.Example.com. A 203.0.113.50 redirect",
		"www.Platform.Example.com. AAAA 2001:db8:0:1::1 redirect optional",
	}
	if got := strings.Join(recordStrings(view.Records), "\n"); got != strings.Join(wantRecords, "\n") {
		t.Fatalf("records:\n%s\nwant:\n%s", got, strings.Join(wantRecords, "\n"))
	}
	od := view.OnDemand
	if od == nil || od.Service != "web" || od.CNAMETarget != "sites.platform.example.com" {
		t.Fatalf("on_demand = %+v", od)
	}
	if got := strings.Join(recordStrings(od.TargetRecords), "\n"); got != "sites.platform.example.com A 203.0.113.50 cname-target\nsites.platform.example.com AAAA 2001:db8:0:1::1 cname-target optional" {
		t.Fatalf("target records = %s", got)
	}
	if got := strings.Join(recordStrings(od.CustomerSubdomain), "\n"); got != "<customer-subdomain> CNAME sites.platform.example.com customer-subdomain" {
		t.Fatalf("customer subdomain = %s", got)
	}
	if got := strings.Join(recordStrings(od.CustomerApex), "\n"); got != "<customer-apex> A 203.0.113.50 customer-apex\n<customer-apex> AAAA 2001:db8:0:1::1 customer-apex optional" {
		t.Fatalf("customer apex = %s", got)
	}
	advisories := strings.Join(view.Advisories, "\n")
	for _, want := range []string{
		"ingress host web-1 has no static IPv4",
		"customer apex A records point at it too",
		"provider.hetzner.primary_ipv4",
		"reports IPv6 network 2001:DB8:0:1::/64; the AAAA records use its first address 2001:db8:0:1::1",
		"AAAA records are optional",
	} {
		if !strings.Contains(advisories, want) {
			t.Fatalf("advisories missing %q:\n%s", want, advisories)
		}
	}
	if strings.Contains(advisories, "--cname-target") {
		t.Fatalf("advisories ask for --cname-target although it was given:\n%s", advisories)
	}
}

func TestIngressDNSHumanOutputWithPinnedPrimaryIP(t *testing.T) {
	text := strings.Replace(ingressDNSOnDemandConfig, "PRIMARY_IP\n", "        primary_ipv4: ingress-v4\n", 1)
	path := writeIngressDNSFixture(t, text, []state.HostFact{{
		Name: "web-1", Pool: "web", User: "root", Provider: "hetzner",
		PublicAddress: "203.0.113.50", IPv4: "203.0.113.50",
	}})
	out, err := runIngressDNS(t, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Platform.Example.com",
		"*.platform.example.com",
		"www.Platform.Example.com.",
		"<customer-subdomain> CNAME <cname-target>",
		"<customer-apex>",
		"pass --cname-target",
	} {
		if !strings.Contains(collapseSpaces(out), want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"AAAA", "no static IPv4"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("output has %q:\n%s", unwanted, out)
		}
	}
}

func TestIngressDNSStaticDomainsOnDedicatedIngressHosts(t *testing.T) {
	path := writeIngressDNSFixture(t, ingressDNSStaticConfig, []state.HostFact{
		{Name: "web-1", Pool: "web", User: "root", PublicAddress: "198.51.100.1", IPv4: "198.51.100.1"},
		{Name: "web-2", Pool: "web", User: "root", PublicAddress: "198.51.100.2", IPv4: "198.51.100.2"},
		{Name: "ingress-1", Pool: "ingress", User: "root", PublicAddress: "::ffff:203.0.113.10", IPv4: "::ffff:203.0.113.10"},
		{Name: "ingress-2", Pool: "ingress", User: "root", PublicAddress: "203.0.113.11", IPv4: "203.0.113.11"},
	})
	out, err := runIngressDNS(t, path, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var view ingressDNSView
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"admin.example.com A 203.0.113.10 domain",
		"admin.example.com A 203.0.113.11 domain",
		"app.example.com A 203.0.113.10 domain",
		"app.example.com A 203.0.113.11 domain",
	}
	if got := strings.Join(recordStrings(view.Records), "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("records:\n%s", got)
	}
	if view.OnDemand != nil {
		t.Fatalf("on_demand = %+v", view.OnDemand)
	}
	if len(view.Advisories) != 2 || strings.Contains(strings.Join(view.Advisories, "\n"), "customer apex") {
		t.Fatalf("advisories = %q", view.Advisories)
	}
}

func TestIngressDNSManualIPNamedHostWithoutFacts(t *testing.T) {
	text := `project: demo
registry: ghcr.io/acme/demo

environments:
  production:
    provider:
      manual: {}
    hosts:
      pools:
        web:
          hosts:
            - 203.0.113.77
            - 2001:db8::77

services:
  web:
    image:
      ref: ghcr.io/acme/demo:web
    pool: web
    scale: 2
    ports: [8080]
    ingress:
      domains: [app.example.com]
`
	path := writeIngressDNSFixture(t, text, nil)
	out, err := runIngressDNS(t, path, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var view ingressDNSView
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatalf("invalid json %q: %v", out, err)
	}
	want := "app.example.com A 203.0.113.77 domain\napp.example.com AAAA 2001:db8::77 domain optional"
	if got := strings.Join(recordStrings(view.Records), "\n"); got != want {
		t.Fatalf("records:\n%s\nwant:\n%s", got, want)
	}
}

func TestIngressDNSHostIPv6Fact(t *testing.T) {
	tests := []struct {
		fact        string
		wantIPv6    string
		wantNetwork string
	}{
		{fact: "2001:db8:0:1::/64", wantIPv6: "2001:db8:0:1::1", wantNetwork: "2001:db8:0:1::/64"},
		{fact: "2001:db8:0:1::5/128", wantIPv6: "2001:db8:0:1::5", wantNetwork: "2001:db8:0:1::5/128"},
		{fact: "2001:db8:0:1::5", wantIPv6: "2001:db8:0:1::5"},
		{fact: "fe80::1%eth0"},
	}
	for _, tt := range tests {
		t.Run(tt.fact, func(t *testing.T) {
			host := scheduler.Host{Name: "web-1", Pool: "web"}
			got := ingressDNSHostFor(host, []state.HostFact{{Name: "web-1", Pool: "web", IPv6: tt.fact}})
			if got.IPv6 != tt.wantIPv6 || got.IPv6Network != tt.wantNetwork {
				t.Fatalf("ipv6 = %q network = %q, want %q %q", got.IPv6, got.IPv6Network, tt.wantIPv6, tt.wantNetwork)
			}
		})
	}
}

func TestIngressDNSOnDemandJSONOmitsEmptyTargetRecords(t *testing.T) {
	path := writeIngressDNSFixture(t, strings.Replace(ingressDNSOnDemandConfig, "PRIMARY_IP\n", "", 1), []state.HostFact{{
		Name: "web-1", Pool: "web", User: "root", PublicAddress: "203.0.113.50", IPv4: "203.0.113.50",
	}})
	out, err := runIngressDNS(t, path, "--json", "--cname-target", "platform.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `"target_records"`) {
		t.Fatalf("json has target_records:\n%s", out)
	}
}

func TestIngressDNSErrors(t *testing.T) {
	onDemand := strings.Replace(ingressDNSOnDemandConfig, "PRIMARY_IP\n", "", 1)
	noIngress := singleHostConfig()
	tests := []struct {
		name   string
		config string
		facts  []state.HostFact
		args   []string
		want   string
	}{
		{name: "not provisioned", config: onDemand, want: "no public IP address is known for ingress host web-1 pool=web (contact web-1)"},
		{
			name:   "fact without address",
			config: onDemand,
			facts:  []state.HostFact{{Name: "web-1", Pool: "web", User: "root"}},
			want:   "ship provision plan production shows them without changes",
		},
		{
			name:   "hostname contact",
			config: onDemand,
			facts:  []state.HostFact{{Name: "web-1", Pool: "web", User: "root", PublicAddress: "web-1.internal.example"}},
			want:   "(contact web-1.internal.example)",
		},
		{name: "no ingress", config: noIngress, want: "environment production has no ingress hosts"},
		{name: "bad cname target", config: onDemand, args: []string{"--cname-target", "https://sites.example.com"}, want: `--cname-target "https://sites.example.com" must be a bare DNS name`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeIngressDNSFixture(t, tt.config, tt.facts)
			_, err := runIngressDNS(t, path, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestHasStaticIPv4(t *testing.T) {
	hetzner := func(ipv4, pool string) config.ProviderConfig {
		return config.ProviderConfig{Hetzner: &config.HetznerConfig{PrimaryIPv4: ipv4, PrimaryIPPool: pool}}
	}
	tests := []struct {
		name     string
		provider config.ProviderConfig
		host     scheduler.Host
		want     bool
	}{
		{name: "hetzner unpinned", provider: hetzner("", ""), host: scheduler.Host{Name: "web-1", Pool: "web"}},
		{name: "hetzner pinned", provider: hetzner("ingress-v4", ""), host: scheduler.Host{Name: "web-1", Pool: "web"}, want: true},
		{name: "hetzner pinned to its pool", provider: hetzner("ingress-v4", "ingress"), host: scheduler.Host{Name: "ingress-1", Pool: "ingress"}, want: true},
		{name: "hetzner pinned to another pool", provider: hetzner("ingress-v4", "ingress"), host: scheduler.Host{Name: "web-1", Pool: "web"}},
		{name: "hetzner ipv6 only", provider: config.ProviderConfig{Hetzner: &config.HetznerConfig{PrimaryIPv6: "v6"}}, host: scheduler.Host{Name: "web-1", Pool: "web"}},
		{name: "vultr reserved", provider: config.ProviderConfig{Vultr: &config.VultrConfig{ReservedIPv4: "r-1"}}, host: scheduler.Host{Name: "web-1", Pool: "web"}, want: true},
		{name: "vultr unreserved", provider: config.ProviderConfig{Vultr: &config.VultrConfig{}}, host: scheduler.Host{Name: "web-1", Pool: "web"}},
		{name: "openstack floating address", provider: config.ProviderConfig{OpenStack: &config.OpenStackConfig{FloatingIP: config.OpenStackFloatingIPConfig{Address: "203.0.113.9"}}}, host: scheduler.Host{Name: "web-1", Pool: "web"}, want: true},
		{name: "openstack allocated floating IP", provider: config.ProviderConfig{OpenStack: &config.OpenStackConfig{FloatingIP: config.OpenStackFloatingIPConfig{NetworkID: "ext"}}}, host: scheduler.Host{Name: "web-1", Pool: "web"}},
		{name: "manual", provider: config.ProviderConfig{Manual: &config.ManualConfig{}}, host: scheduler.Host{Name: "web-1", Pool: "web"}, want: true},
		{name: "pinned host", provider: hetzner("", ""), host: scheduler.Host{Name: "web-1", Pool: "web", PinnedAddress: "203.0.113.5"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasStaticIPv4(config.Environment{Provider: tt.provider}, tt.host); got != tt.want {
				t.Fatalf("hasStaticIPv4 = %v, want %v", got, tt.want)
			}
		})
	}
}

func collapseSpaces(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
