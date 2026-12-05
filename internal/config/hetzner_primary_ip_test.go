package config

import (
	"strings"
	"testing"
)

func TestLoadParsesHetznerPrimaryIPsPerEnvironment(t *testing.T) {
	text := strings.Replace(minimalConfigYAML(), "        ssh_allowed_cidrs: [0.0.0.0/0]\n", "        ssh_allowed_cidrs: [0.0.0.0/0]\n        primary_ipv4: \"::ffff:203.0.113.10\"\n        primary_ipv6: 2001:DB8:0::/64\n", 1)
	text = strings.Replace(text, "services:\n", `  staging:
    provider:
      hetzner:
        location: ash
        server_type: cpx11
        image: ubuntu-24.04
        ssh_allowed_cidrs: [0.0.0.0/0]
    hosts:
      pools:
        web:
          count: 2

services:
`, 1)
	cfg, err := loadConfigText(t, text)
	if err != nil {
		t.Fatal(err)
	}
	prod := cfg.Environments["production"].Provider.Hetzner
	if prod.PrimaryIPv4 != "::ffff:203.0.113.10" || prod.PrimaryIPv6 != "2001:DB8:0::/64" {
		t.Fatalf("production primary IPs = %q %q; spelling must be kept", prod.PrimaryIPv4, prod.PrimaryIPv6)
	}
	if !prod.PrimaryIPAppliesTo("web") {
		t.Fatal("pin without primary_ip_pool should apply to the single host")
	}
	staging := cfg.Environments["staging"].Provider.Hetzner
	if staging.PrimaryIPv4 != "" || staging.PrimaryIPv6 != "" || staging.PrimaryIPAppliesTo("web") {
		t.Fatalf("staging inherited a primary IP: %+v", staging)
	}
}

func TestValidateHetznerPrimaryIPs(t *testing.T) {
	tests := []struct {
		name    string
		hetzner func(*HetznerConfig)
		pools   map[string]Pool
		want    string
	}{
		{name: "id", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "4711" }},
		{name: "name", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4, h.PrimaryIPv6 = "ingress-v4", "ingress_v6.prod" }},
		{name: "ipv4 address", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "203.0.113.10" }},
		{name: "mapped ipv4 address", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "::ffff:203.0.113.10" }},
		{name: "ipv6 address", hetzner: func(h *HetznerConfig) { h.PrimaryIPv6 = "2001:db8::1" }},
		{name: "ipv6 network", hetzner: func(h *HetznerConfig) { h.PrimaryIPv6 = "2001:db8::/64" }},
		{
			name:    "pool with one host",
			hetzner: func(h *HetznerConfig) { h.PrimaryIPv4, h.PrimaryIPPool = "ingress-v4", "ingress" },
			pools:   map[string]Pool{"web": {Count: 3}, "ingress": {Count: 1}},
		},
		{
			name:    "host shared by pools counts once",
			hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "ingress-v4" },
			pools:   map[string]Pool{"web": {Hosts: []string{"edge"}}, "ingress": {Hosts: []string{"edge"}}},
		},
		{name: "whitespace", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "ingress v4" }, want: `primary_ipv4 "ingress v4" cannot contain whitespace`},
		{name: "blank", hetzner: func(h *HetznerConfig) { h.PrimaryIPv6 = "  " }, want: `primary_ipv6 "  " cannot contain whitespace`},
		{name: "zero id", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "0" }, want: `primary_ipv4 "0" must be a positive Primary IP ID`},
		{name: "ipv6 in primary_ipv4", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "2001:db8::1" }, want: `primary_ipv4 "2001:db8::1" must be an IPv4 address`},
		{name: "ipv4 in primary_ipv6", hetzner: func(h *HetznerConfig) { h.PrimaryIPv6 = "203.0.113.10" }, want: `primary_ipv6 "203.0.113.10" must be an IPv6 address`},
		{name: "ipv4 network", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "203.0.113.0/24" }, want: `primary_ipv4 "203.0.113.0/24" must be an IPv4 address, not a network`},
		{name: "bad ipv4", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "203.0.113.300" }, want: `primary_ipv4 "203.0.113.300" is not a valid IPv4 address`},
		{name: "bad ipv6", hetzner: func(h *HetznerConfig) { h.PrimaryIPv6 = "2001:db8::zz" }, want: `primary_ipv6 "2001:db8::zz" is not a valid IPv6 address`},
		{name: "zoned ipv6", hetzner: func(h *HetznerConfig) { h.PrimaryIPv6 = "fe80::1%eth0" }, want: `primary_ipv6 "fe80::1%eth0" must be an IPv6 address`},
		{name: "bad name", hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "ingress@v4" }, want: `primary_ipv4 "ingress@v4" must be a Primary IP ID, a name`},
		{
			name:    "pool scale greater than one",
			hetzner: func(h *HetznerConfig) { h.PrimaryIPv4 = "ingress-v4" },
			pools:   map[string]Pool{"web": {Count: 2}},
			want:    `provider.hetzner pins a Primary IP, which is assigned to one server, but the environment has 2 hosts; set primary_ip_pool`,
		},
		{
			name:    "several pools without primary_ip_pool",
			hetzner: func(h *HetznerConfig) { h.PrimaryIPv6 = "ingress-v6" },
			pools:   map[string]Pool{"web": {Count: 1}, "ingress": {Count: 1}},
			want:    `the environment has 2 hosts`,
		},
		{
			name:    "primary_ip_pool with several hosts",
			hetzner: func(h *HetznerConfig) { h.PrimaryIPv4, h.PrimaryIPPool = "ingress-v4", "web" },
			pools:   map[string]Pool{"web": {Hosts: []string{"a", "b"}}},
			want:    `primary_ip_pool "web" has 2 hosts; a Primary IP is assigned to one server`,
		},
		{
			name:    "unknown primary_ip_pool",
			hetzner: func(h *HetznerConfig) { h.PrimaryIPv4, h.PrimaryIPPool = "ingress-v4", "edge" },
			want:    `primary_ip_pool "edge" does not name a pool in hosts.pools`,
		},
		{
			name:    "primary_ip_pool without an address",
			hetzner: func(h *HetznerConfig) { h.PrimaryIPPool = "web" },
			want:    `primary_ip_pool requires primary_ipv4 or primary_ipv6`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := minimalValidConfig()
			env := cfg.Environments["production"]
			tt.hetzner(env.Provider.Hetzner)
			if tt.pools != nil {
				env.Hosts.Pools = tt.pools
				cfg.Services["web"] = Service{Pool: "web", Scale: 1, Image: ImageSpec{Ref: "example/web"}}
			}
			cfg.Environments["production"] = env
			err := cfg.Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}
