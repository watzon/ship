package hetzner

import (
	"context"
	"strings"
	"testing"

	"github.com/watzon/ship/internal/config"
)

func testPrimaryIPs() []PrimaryIP {
	return []PrimaryIP{
		{ID: 41, Name: "ingress-v4", IP: "203.0.113.50", Type: "ipv4", AutoDelete: true, Location: PrimaryIPLocation{Name: "ash"}},
		{ID: 42, Name: "ingress-v6", IP: "2001:db8:0:1::/64", Type: "ipv6", Location: PrimaryIPLocation{Name: "ash"}},
		{ID: 43, Name: "far-v4", IP: "198.51.100.7", Type: "ipv4", Location: PrimaryIPLocation{Name: "fsn1"}},
	}
}

func int64Ptr(v int64) *int64 { return &v }

func TestReconcileAttachesPinnedPrimaryIPs(t *testing.T) {
	tests := []struct {
		name     string
		ipv4     string
		ipv6     string
		pageSize int
	}{
		{name: "by name", ipv4: "ingress-v4", ipv6: "ingress-v6"},
		{name: "by id", ipv4: "41", ipv6: "42"},
		{name: "by address in another spelling", ipv4: "::ffff:203.0.113.50", ipv6: "2001:DB8:0:1::1", pageSize: 1},
		{name: "by ipv6 network", ipv4: "203.0.113.50", ipv6: "2001:db8:0:1:0::/64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeHetznerAPI(t, nil)
			api.primaryIPs = testPrimaryIPs()
			api.primaryIPPageSize = tt.pageSize
			env := testEnvironment(1)
			env.Provider.Hetzner.PrimaryIPv4 = tt.ipv4
			env.Provider.Hetzner.PrimaryIPv6 = tt.ipv6

			result, err := api.client().Reconcile(context.Background(), "demo", "production", env)
			if err != nil {
				t.Fatal(err)
			}
			if len(api.creates) != 1 {
				t.Fatalf("creates = %+v", api.creates)
			}
			net := api.creates[0].PublicNet
			if net["ipv4"] != float64(41) || net["ipv6"] != float64(42) || net["enable_ipv4"] != true || net["enable_ipv6"] != true {
				t.Fatalf("public_net = %+v", net)
			}
			host := result.Created[0]
			if host.PublicAddress != "203.0.113.50" || host.IPv6 != "2001:db8:0:1::/64" {
				t.Fatalf("host addresses = %q %q; want the provider's spelling", host.PublicAddress, host.IPv6)
			}
			if env.Provider.Hetzner.PrimaryIPv4 != tt.ipv4 || env.Provider.Hetzner.PrimaryIPv6 != tt.ipv6 {
				t.Fatalf("config spelling changed: %+v", env.Provider.Hetzner)
			}
			if !containsString(api.mutations, "PUT /primary_ips/41") || containsString(api.mutations, "PUT /primary_ips/42") {
				t.Fatalf("auto_delete updates = %v; want only 41, which had auto_delete on", api.mutations)
			}
			if api.primaryIPs[0].AutoDelete {
				t.Fatal("primary IP 41 still has auto_delete on")
			}
		})
	}
}

func TestReconcileWithoutPrimaryIPKeepsDefaultPublicNet(t *testing.T) {
	api := newFakeHetznerAPI(t, nil)
	if _, err := api.client().Reconcile(context.Background(), "demo", "production", testEnvironment(1)); err != nil {
		t.Fatal(err)
	}
	if api.creates[0].PublicNet != nil {
		t.Fatalf("public_net = %+v", api.creates[0].PublicNet)
	}
}

func TestReconcileAttachesPrimaryIPOnlyToItsPool(t *testing.T) {
	api := newFakeHetznerAPI(t, nil)
	api.primaryIPs = testPrimaryIPs()
	env := testEnvironment(2)
	env.Hosts.Pools["ingress"] = config.Pool{Count: 1}
	env.Provider.Hetzner.PrimaryIPv4 = "ingress-v4"
	env.Provider.Hetzner.PrimaryIPPool = "ingress"
	if _, err := api.client().Reconcile(context.Background(), "demo", "production", env); err != nil {
		t.Fatal(err)
	}
	pinned := 0
	for _, create := range api.creates {
		if create.PublicNet != nil {
			pinned++
			if create.Labels[LabelPool] != "ingress" || create.PublicNet["ipv4"] != float64(41) {
				t.Fatalf("pinned create = %+v", create)
			}
		}
	}
	if len(api.creates) != 3 || pinned != 1 {
		t.Fatalf("creates = %+v", api.creates)
	}
}

func TestReconcileRefusesUnusablePrimaryIPsBeforeAnyChange(t *testing.T) {
	tests := []struct {
		name     string
		ipv4     string
		ipv6     string
		existing []Server
		assign   map[int64]int64
		want     string
	}{
		{name: "ipv6 Primary IP in primary_ipv4", ipv4: "ingress-v6", want: `provider.hetzner.primary_ipv4 "ingress-v6" is Primary IP 42 (2001:db8:0:1::/64), which is an ipv6 address; primary_ipv4 needs an ipv4 Primary IP`},
		{name: "ipv4 Primary IP in primary_ipv6", ipv6: "41", want: `primary_ipv6 needs an ipv6 Primary IP`},
		{name: "unknown name", ipv4: "missing", want: `provider.hetzner.primary_ipv4 "missing": no Primary IP in this Hetzner project is named missing`},
		{name: "unknown id", ipv4: "99", want: `provider.hetzner.primary_ipv4 "99": look up Primary IP by ID`},
		{name: "unknown address", ipv4: "192.0.2.200", want: `no Primary IP in this Hetzner project has address 192.0.2.200`},
		{name: "assigned to another server", ipv4: "ingress-v4", assign: map[int64]int64{41: 999}, want: `(Primary IP 41, 203.0.113.50) is assigned to server 999, so Ship cannot attach it to new host web-1`},
		{name: "other location", ipv4: "far-v4", want: `is in location fsn1, but host web-1 is planned in ash`},
		{
			name:     "existing host without the Primary IP",
			ipv4:     "ingress-v4",
			existing: []Server{{ID: 10, Name: "web-1", Labels: shipLabels("demo", "production", "web")}},
			want:     `is not assigned to server 10, which already runs host web-1`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeHetznerAPI(t, tt.existing)
			api.primaryIPs = testPrimaryIPs()
			for i := range api.primaryIPs {
				if server, ok := tt.assign[api.primaryIPs[i].ID]; ok {
					api.primaryIPs[i].AssigneeID = int64Ptr(server)
				}
			}
			env := testEnvironment(1)
			env.Provider.Hetzner.PrimaryIPv4 = tt.ipv4
			env.Provider.Hetzner.PrimaryIPv6 = tt.ipv6
			_, err := api.client().Reconcile(context.Background(), "demo", "production", env)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if len(api.mutations) != 0 {
				t.Fatalf("provider changes before refusal: %v", api.mutations)
			}
		})
	}
}

func TestReconcileKeepsPrimaryIPOnExistingServer(t *testing.T) {
	existing := []Server{{
		ID:         10,
		Name:       "web-1",
		Labels:     shipLabels("demo", "production", "web"),
		PrivateNet: []PrivateNet{{Network: 300}},
		PublicNet:  PublicNet{IPv4: PublicIPv4{ID: 41, IP: "203.0.113.50"}, Firewalls: []ServerFirewall{{ID: 400}}},
	}}
	api := newFakeHetznerAPI(t, existing)
	api.primaryIPs = testPrimaryIPs()
	api.primaryIPs[0].AssigneeID = int64Ptr(10)
	env := testEnvironment(1)
	env.Provider.Hetzner.PrimaryIPv4 = "203.0.113.50"
	result, err := api.client().Reconcile(context.Background(), "demo", "production", env)
	if err != nil {
		t.Fatal(err)
	}
	if len(api.creates) != 0 || len(result.Existing) != 1 {
		t.Fatalf("creates = %+v, result = %+v", api.creates, result)
	}
	if api.primaryIPs[0].AutoDelete {
		t.Fatal("auto_delete is still on for the existing server's Primary IP")
	}
}

func TestPrimaryIPSurvivesDecommissionAndReattaches(t *testing.T) {
	api := newFakeHetznerAPI(t, nil)
	api.primaryIPs = testPrimaryIPs()
	env := testEnvironment(1)
	env.Provider.Hetzner.PrimaryIPv4 = "ingress-v4"
	client := api.client()

	first, err := client.Reconcile(context.Background(), "demo", "production", env)
	if err != nil {
		t.Fatal(err)
	}
	created := first.Created[0]
	api.existing = []Server{{ID: 100, Name: created.Name, Labels: created.Labels, PublicNet: PublicNet{IPv4: PublicIPv4{ID: 41, IP: created.PublicAddress}}}}
	if _, err := client.Decommission(context.Background(), "demo", "production"); err != nil {
		t.Fatal(err)
	}
	api.existing = nil
	if len(api.primaryIPs) != 3 || api.primaryIPs[0].ID != 41 || api.primaryIPs[0].AssigneeID != nil {
		t.Fatalf("primary IPs after decommission = %+v; want 41 kept and unassigned", api.primaryIPs)
	}

	second, err := client.Reconcile(context.Background(), "demo", "production", env)
	if err != nil {
		t.Fatal(err)
	}
	if len(api.creates) != 2 || api.creates[1].PublicNet["ipv4"] != float64(41) {
		t.Fatalf("creates = %+v", api.creates)
	}
	if second.Created[0].PublicAddress != created.PublicAddress {
		t.Fatalf("address after reprovision = %q, want %q", second.Created[0].PublicAddress, created.PublicAddress)
	}
}

func TestCreateHostRefusesPrimaryIPHeldByOldServer(t *testing.T) {
	existing := []Server{{ID: 10, Name: "web-1", Labels: shipLabels("demo", "production", "web")}}
	api := newFakeHetznerAPI(t, existing)
	api.primaryIPs = testPrimaryIPs()
	api.primaryIPs[0].AssigneeID = int64Ptr(10)
	env := testEnvironment(1)
	env.Provider.Hetzner.PrimaryIPv4 = "ingress-v4"
	plan := DesiredServersFor("demo", "production", env)[0]
	_, err := api.client().CreateHost(context.Background(), "demo", "production", env, plan)
	if err == nil || !strings.Contains(err.Error(), "is assigned to server 10") {
		t.Fatalf("err = %v", err)
	}
	if len(api.mutations) != 0 {
		t.Fatalf("provider changes before refusal: %v", api.mutations)
	}
}

func TestPrimaryIPMatchesAddress(t *testing.T) {
	tests := []struct {
		ip, ref string
		want    bool
	}{
		{"203.0.113.50", "203.0.113.50", true},
		{"203.0.113.50", "::ffff:203.0.113.50", true},
		{"203.0.113.50", "203.0.113.51", false},
		{"2001:db8:0:1::/64", "2001:db8:0:1::1", true},
		{"2001:db8:0:1::/64", "2001:DB8:0:1:ffff::9", true},
		{"2001:db8:0:1::/64", "2001:db8:0:2::1", false},
		{"2001:db8:0:1::/64", "2001:db8:0:1::/64", true},
		{"2001:db8:0:1::/64", "2001:db8::/48", false},
	}
	for _, tt := range tests {
		if got := primaryIPMatchesAddress(PrimaryIP{IP: tt.ip}, tt.ref); got != tt.want {
			t.Errorf("primaryIPMatchesAddress(%q, %q) = %v, want %v", tt.ip, tt.ref, got, tt.want)
		}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
