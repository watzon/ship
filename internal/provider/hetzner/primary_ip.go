package hetzner

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/ipaddr"
	"github.com/watzon/ship/internal/provider"
)

const (
	primaryIPTypeIPv4 = "ipv4"
	primaryIPTypeIPv6 = "ipv6"
)

// pinnedPrimaryIP is a Primary IP resolved from provider.hetzner.primary_ipv4
// or primary_ipv6. field and ref name the config setting for error messages.
type pinnedPrimaryIP struct {
	field string
	ref   string
	ip    PrimaryIP
}

// preparePrimaryIPs resolves the pinned Primary IPs and checks them against
// every planned host they apply to before Reconcile changes anything: a host
// that exists must already hold them, and a host Ship will create needs them
// unassigned and in its location. It then turns off auto_delete so deleting
// the server leaves the address for the next one.
func (c Client) preparePrimaryIPs(ctx context.Context, project, environment string, cfg config.HetznerConfig, desired []provider.HostPlan) ([]pinnedPrimaryIP, error) {
	pins, err := c.resolvePrimaryIPs(ctx, cfg)
	if err != nil || len(pins) == 0 {
		return pins, err
	}
	existing, err := c.List(ctx, project, environment)
	if err != nil {
		return nil, err
	}
	serverIDs := map[string]int64{}
	for _, host := range existing {
		id, err := strconv.ParseInt(host.ID, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("server id for %s must be numeric: %w", host.Name, err)
		}
		logical := provider.LogicalName(host)
		if _, ok := serverIDs[logical]; ok && host.Name != logical {
			continue
		}
		serverIDs[logical] = id
	}
	applied := false
	for _, plan := range desired {
		if !cfg.PrimaryIPAppliesTo(plan.Pool) {
			continue
		}
		applied = true
		if err := checkPrimaryIPs(pins, plan, serverIDs[plan.Name]); err != nil {
			return nil, err
		}
	}
	if !applied {
		return pins, nil
	}
	return pins, c.keepPrimaryIPs(ctx, pins)
}

func (c Client) resolvePrimaryIPs(ctx context.Context, cfg config.HetznerConfig) ([]pinnedPrimaryIP, error) {
	var pins []pinnedPrimaryIP
	for _, want := range []struct{ field, ref, typ string }{
		{"primary_ipv4", cfg.PrimaryIPv4, primaryIPTypeIPv4},
		{"primary_ipv6", cfg.PrimaryIPv6, primaryIPTypeIPv6},
	} {
		if want.ref == "" {
			continue
		}
		ip, err := c.ResolvePrimaryIP(ctx, want.ref)
		if err != nil {
			return nil, fmt.Errorf("provider.hetzner.%s %q: %w", want.field, want.ref, err)
		}
		if ip.Type != want.typ {
			return nil, fmt.Errorf("provider.hetzner.%s %q is Primary IP %d (%s), which is an %s address; %s needs an %s Primary IP", want.field, want.ref, ip.ID, ip.IP, ip.Type, want.field, want.typ)
		}
		pins = append(pins, pinnedPrimaryIP{field: want.field, ref: want.ref, ip: ip})
	}
	return pins, nil
}

// checkPrimaryIPs checks pins for plan. serverID is the existing server that
// fulfills plan, or 0 when Ship will create it.
func checkPrimaryIPs(pins []pinnedPrimaryIP, plan provider.HostPlan, serverID int64) error {
	for _, pin := range pins {
		label := fmt.Sprintf("provider.hetzner.%s %q (Primary IP %d, %s)", pin.field, pin.ref, pin.ip.ID, pin.ip.IP)
		assignee := pin.ip.AssigneeID
		if serverID != 0 {
			if assignee == nil || *assignee != serverID {
				return fmt.Errorf("%s is not assigned to server %d, which already runs host %s; Hetzner assigns a Primary IP only to a powered-off server, so Ship does not move it: assign it in the Hetzner console or replace the server, and nothing was changed", label, serverID, plan.Name)
			}
			continue
		}
		if assignee != nil {
			return fmt.Errorf("%s is assigned to server %d, so Ship cannot attach it to new host %s; a Primary IP belongs to one server at a time: delete that server or unassign the Primary IP first, and nothing was changed", label, *assignee, plan.Name)
		}
		if location := pin.ip.Location.Name; location != "" && plan.Location != "" && !strings.EqualFold(location, plan.Location) {
			return fmt.Errorf("%s is in location %s, but host %s is planned in %s; Hetzner attaches a Primary IP only to a server in its location, and nothing was changed", label, location, plan.Name, plan.Location)
		}
	}
	return nil
}

// keepPrimaryIPs turns off auto_delete on pins, so Hetzner keeps the address
// when the server is deleted and the next server can take it over.
func (c Client) keepPrimaryIPs(ctx context.Context, pins []pinnedPrimaryIP) error {
	if c.DryRun {
		return nil
	}
	for _, pin := range pins {
		if !pin.ip.AutoDelete {
			continue
		}
		var out primaryIPResponse
		path := "/primary_ips/" + strconv.FormatInt(pin.ip.ID, 10)
		if err := c.request(ctx, http.MethodPut, path, map[string]any{"auto_delete": false}, &out); err != nil {
			return fmt.Errorf("turn off auto_delete on provider.hetzner.%s %q: %w", pin.field, pin.ref, err)
		}
	}
	return nil
}

// ResolvePrimaryIP finds a Primary IP by numeric ID, by address, or by name.
// An IPv6 Primary IP is a /64 network, so an IPv6 address matches the network
// that contains it. Addresses are compared canonically and never rewritten.
func (c Client) ResolvePrimaryIP(ctx context.Context, ref string) (PrimaryIP, error) {
	if !c.TokenPresent() {
		return PrimaryIP{}, fmt.Errorf("HCLOUD_TOKEN is required")
	}
	if strings.Trim(ref, "0123456789") == "" {
		var out primaryIPResponse
		if err := c.request(ctx, http.MethodGet, "/primary_ips/"+ref, nil, &out); err != nil {
			return PrimaryIP{}, fmt.Errorf("look up Primary IP by ID: %w", err)
		}
		return out.PrimaryIP, nil
	}
	if ipaddr.Is(ref) || strings.Contains(ref, "/") {
		ips, err := c.listPrimaryIPs(ctx, url.Values{})
		if err != nil {
			return PrimaryIP{}, err
		}
		for _, ip := range ips {
			if primaryIPMatchesAddress(ip, ref) {
				return ip, nil
			}
		}
		return PrimaryIP{}, fmt.Errorf("no Primary IP in this Hetzner project has address %s", ref)
	}
	ips, err := c.listPrimaryIPs(ctx, url.Values{"name": []string{ref}})
	if err != nil {
		return PrimaryIP{}, err
	}
	for _, ip := range ips {
		if ip.Name == ref {
			return ip, nil
		}
	}
	return PrimaryIP{}, fmt.Errorf("no Primary IP in this Hetzner project is named %s", ref)
}

func (c Client) listPrimaryIPs(ctx context.Context, values url.Values) ([]PrimaryIP, error) {
	var ips []PrimaryIP
	page := 1
	for {
		values.Set("page", strconv.Itoa(page))
		var out listPrimaryIPsResponse
		if err := c.request(ctx, http.MethodGet, "/primary_ips?"+values.Encode(), nil, &out); err != nil {
			return nil, err
		}
		ips = append(ips, out.PrimaryIPs...)
		if out.Meta.Pagination.NextPage == nil {
			return ips, nil
		}
		page = *out.Meta.Pagination.NextPage
	}
}

func primaryIPMatchesAddress(ip PrimaryIP, ref string) bool {
	if ipaddr.Equal(ip.IP, ref) {
		return true
	}
	network, err := netip.ParsePrefix(ip.IP)
	if err != nil {
		return false
	}
	if want, err := netip.ParsePrefix(ref); err == nil {
		return want.Masked() == network.Masked()
	}
	addr, ok := ipaddr.Parse(ref)
	return ok && network.Contains(addr)
}
