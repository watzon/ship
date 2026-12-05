package cli

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/watzon/ship/internal/cli/ui"
	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/ingress"
	"github.com/watzon/ship/internal/ipaddr"
	"github.com/watzon/ship/internal/scheduler"
	"github.com/watzon/ship/internal/state"
)

const (
	dnsPlaceholderTarget    = "<cname-target>"
	dnsPlaceholderSubdomain = "<customer-subdomain>"
	dnsPlaceholderApex      = "<customer-apex>"
)

type ingressDNSView struct {
	Environment string              `json:"environment"`
	Hosts       []ingressDNSHost    `json:"hosts"`
	Records     []ingressDNSRecord  `json:"records"`
	OnDemand    *ingressDNSOnDemand `json:"on_demand,omitempty"`
	Advisories  []string            `json:"advisories,omitempty"`
}

// ingressDNSHost is one ingress host and the addresses DNS records point at.
// IPv6Network is set when the provider reports the host's IPv6 network rather
// than an address; IPv6 is then the first address in it.
type ingressDNSHost struct {
	Name        string `json:"name"`
	Pool        string `json:"pool"`
	IPv4        string `json:"ipv4,omitempty"`
	IPv6        string `json:"ipv6,omitempty"`
	IPv6Network string `json:"ipv6_network,omitempty"`
	StaticIPv4  bool   `json:"static_ipv4"`
}

// ingressDNSRecord is one DNS record. Optional marks AAAA records, which
// should be published only once IPv6 reaches the ingress host.
type ingressDNSRecord struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Value    string `json:"value"`
	Kind     string `json:"kind"`
	Service  string `json:"service,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

type ingressDNSOnDemand struct {
	Service           string             `json:"service"`
	CNAMETarget       string             `json:"cname_target,omitempty"`
	TargetRecords     []ingressDNSRecord `json:"target_records,omitempty"`
	CustomerSubdomain []ingressDNSRecord `json:"customer_subdomain"`
	CustomerApex      []ingressDNSRecord `json:"customer_apex"`
}

func ingressCmd(opts *options) *cobra.Command {
	cmd := &cobra.Command{Use: "ingress", Short: "Inspect public ingress"}
	var jsonOutput bool
	var cnameTarget string
	dns := &cobra.Command{
		Use:   "dns ENV",
		Short: "Print the DNS records that point domains at the ingress hosts",
		Long: "Print the DNS records that point domains at the ingress hosts.\n\n" +
			"Lists A and AAAA records for every ingress domain, wildcard domain, and redirect source, " +
			"using the addresses in the host facts that ship provision apply saves, or pinned host addresses. " +
			"With on-demand TLS it also shows the records customers add for their own domains. " +
			"Ship manages no DNS: add the records at your DNS host.",
		Args: ui.ExactArgs(ui.Env),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateDNSTarget(cnameTarget); err != nil {
				return err
			}
			cfg, env, store, err := environmentContext(opts, args[0])
			if err != nil {
				return err
			}
			view, err := buildIngressDNSView(cfg, env, store, args[0], cnameTarget)
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), view)
			}
			renderIngressDNS(cmd.OutOrStdout(), view)
			return nil
		},
	}
	dns.Flags().BoolVar(&jsonOutput, "json", false, "print DNS records as JSON")
	dns.Flags().StringVar(&cnameTarget, "cname-target", "", "host name customers CNAME their domains to with on-demand TLS, for example sites.example.com")
	cmd.AddCommand(dns)
	return cmd
}

func validateDNSTarget(target string) error {
	if target == "" {
		return nil
	}
	if strings.ContainsAny(target, " \t\r\n/:*@?#") || strings.HasPrefix(target, ".") || ipaddr.Is(target) {
		return fmt.Errorf("--cname-target %q must be a bare DNS name, such as sites.example.com", target)
	}
	return nil
}

func buildIngressDNSView(cfg *config.Config, env config.Environment, store state.Store, envName, cnameTarget string) (ingressDNSView, error) {
	view := ingressDNSView{Environment: envName}
	hosts, err := resolvedHostsForEnvironment(store, envName, env)
	if err != nil {
		return view, err
	}
	placements, err := scheduler.PlaceServicesOnHosts(cfg, hosts)
	if err != nil {
		return view, err
	}
	ingressHosts := ingress.HostsFor(cfg, hosts, placements)
	if len(ingressHosts) == 0 {
		return view, fmt.Errorf("environment %s has no ingress hosts: no service sets ingress.domains or ingress.on_demand", envName)
	}
	facts, err := store.ReadHostFacts(envName)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return view, err
	}
	var missing []string
	for _, host := range ingressHosts {
		entry := ingressDNSHostFor(host, facts)
		if entry.IPv4 == "" && entry.IPv6 == "" {
			missing = append(missing, fmt.Sprintf("%s pool=%s (contact %s)", host.Name, host.Pool, host.ContactTarget()))
			continue
		}
		entry.StaticIPv4 = hasStaticIPv4(env, host)
		view.Hosts = append(view.Hosts, entry)
	}
	if len(missing) > 0 {
		return view, fmt.Errorf("no public IP address is known for ingress host %s; Ship reads addresses from the host facts that ship provision apply saves (ship provision plan %s shows them without changes), or from hosts.pools.<pool>.pin for a server Ship did not create", strings.Join(missing, ", "), envName)
	}

	for _, name := range sortedServiceNames(cfg.Services) {
		svc := cfg.Services[name]
		if svc.Ingress == nil {
			continue
		}
		for _, domain := range svc.Ingress.Domains {
			kind := "domain"
			if config.IsWildcardDomain(domain) {
				kind = "wildcard"
			}
			view.Records = append(view.Records, addressRecords(domain, kind, name, view.Hosts)...)
		}
		for _, redirect := range svc.Ingress.Redirects {
			for _, from := range redirect.From {
				view.Records = append(view.Records, addressRecords(from, "redirect", name, view.Hosts)...)
			}
		}
	}

	_, onDemand := cfg.ActiveOnDemandTLSAsk()
	if onDemand {
		view.OnDemand = onDemandDNS(cfg.OnDemandTLSService(), cnameTarget, view.Hosts, view.Records)
		if cnameTarget == "" {
			view.Advisories = append(view.Advisories, "pass --cname-target with the host name customers CNAME their subdomains to, such as sites.example.com, to print its records")
		}
	}
	view.Advisories = append(view.Advisories, ingressDNSAdvisories(env, view.Hosts, onDemand)...)
	return view, nil
}

func ingressDNSHostFor(host scheduler.Host, facts []state.HostFact) ingressDNSHost {
	entry := ingressDNSHost{Name: host.Name, Pool: host.Pool}
	var fact state.HostFact
	for _, candidate := range facts {
		if strings.TrimSpace(candidate.Name) == host.Name && strings.TrimSpace(candidate.Pool) == host.Pool {
			fact = candidate
			break
		}
	}
	for _, address := range []string{fact.IPv4, fact.PublicAddress, host.ContactTarget()} {
		addr, ok := ipaddr.Parse(address)
		if !ok {
			continue
		}
		if addr.Is4() && entry.IPv4 == "" {
			entry.IPv4 = strings.TrimSpace(address)
			if strings.Contains(entry.IPv4, ":") {
				// An A record holds only the dotted form, so an IPv4-mapped
				// spelling is written unmapped here; the fact is unchanged.
				entry.IPv4 = addr.String()
			}
		}
		if addr.Is6() && addr.Zone() == "" && entry.IPv6 == "" {
			entry.IPv6 = strings.TrimSpace(address)
		}
	}
	if entry.IPv6 == "" && fact.IPv6 != "" {
		if network, err := netip.ParsePrefix(fact.IPv6); err == nil && network.Addr().Is6() {
			entry.IPv6Network = fact.IPv6
			if network.IsSingleIP() {
				entry.IPv6 = network.Addr().String()
			} else {
				entry.IPv6 = network.Masked().Addr().Next().String()
			}
		} else if addr, ok := ipaddr.Parse(fact.IPv6); ok && addr.Is6() && addr.Zone() == "" {
			entry.IPv6 = fact.IPv6
		}
	}
	return entry
}

// hasStaticIPv4 reports whether host keeps its public IPv4 address when its
// server is replaced: Ship did not create it, or the provider pins a static
// address to it.
func hasStaticIPv4(env config.Environment, host scheduler.Host) bool {
	if host.PinnedAddress != "" || !env.Provider.CreatesServers() {
		return true
	}
	p := env.Provider
	switch {
	case p.Hetzner != nil:
		return p.Hetzner.PrimaryIPv4 != "" && p.Hetzner.PrimaryIPAppliesTo(host.Pool)
	case p.Vultr != nil:
		return p.Vultr.ReservedIPv4 != ""
	case p.OpenStack != nil:
		return p.OpenStack.FloatingIP.Requested() && p.OpenStack.FloatingIP.Address != ""
	}
	return false
}

func staticIPv4Setting(p config.ProviderConfig) string {
	switch {
	case p.Hetzner != nil:
		return "set provider.hetzner.primary_ipv4 (and primary_ip_pool when the environment has several hosts) to a Hetzner Primary IP"
	case p.Vultr != nil:
		return "set provider.vultr.reserved_ipv4 to a Vultr reserved IP"
	case p.OpenStack != nil:
		return "set provider.openstack.floating_ip.address to a reserved floating IP"
	}
	return "Ship has no static IP setting for provider " + p.Name() + ", so keep this server or pin a server with a static address in hosts.pools.<pool>.pin"
}

func addressRecords(name, kind, service string, hosts []ingressDNSHost) []ingressDNSRecord {
	var records []ingressDNSRecord
	for _, host := range hosts {
		if host.IPv4 != "" {
			records = append(records, ingressDNSRecord{Name: name, Type: "A", Value: host.IPv4, Kind: kind, Service: service})
		}
	}
	for _, host := range hosts {
		if host.IPv6 != "" {
			records = append(records, ingressDNSRecord{Name: name, Type: "AAAA", Value: host.IPv6, Kind: kind, Service: service, Optional: true})
		}
	}
	return records
}

func onDemandDNS(service, target string, hosts []ingressDNSHost, records []ingressDNSRecord) *ingressDNSOnDemand {
	out := &ingressDNSOnDemand{Service: service, CNAMETarget: target}
	cname := target
	if cname == "" {
		cname = dnsPlaceholderTarget
	}
	if !hasDNSRecordFor(records, cname) {
		out.TargetRecords = addressRecords(cname, "cname-target", service, hosts)
	}
	out.CustomerSubdomain = []ingressDNSRecord{{Name: dnsPlaceholderSubdomain, Type: "CNAME", Value: cname, Kind: "customer-subdomain"}}
	out.CustomerApex = addressRecords(dnsPlaceholderApex, "customer-apex", "", hosts)
	return out
}

func hasDNSRecordFor(records []ingressDNSRecord, name string) bool {
	want := strings.ToLower(strings.TrimSuffix(name, "."))
	for _, record := range records {
		if strings.ToLower(strings.TrimSuffix(record.Name, ".")) == want {
			return true
		}
	}
	return false
}

func ingressDNSAdvisories(env config.Environment, hosts []ingressDNSHost, onDemand bool) []string {
	var advisories []string
	for _, host := range hosts {
		if host.IPv4 != "" && !host.StaticIPv4 {
			msg := fmt.Sprintf("ingress host %s has no static IPv4: replacing its %s server changes the address, and every A record above must be updated", host.Name, env.Provider.Name())
			if onDemand {
				msg += "; customer apex A records point at it too and cannot use a CNAME, so pin a static IP before customers add them"
			}
			advisories = append(advisories, msg+"; "+staticIPv4Setting(env.Provider))
		}
		if host.IPv6Network != "" {
			advisories = append(advisories, fmt.Sprintf("ingress host %s reports IPv6 network %s; the AAAA records use its first address %s, which the server must answer on", host.Name, host.IPv6Network, host.IPv6))
		}
	}
	for _, host := range hosts {
		if host.IPv6 != "" {
			advisories = append(advisories, "AAAA records are optional: publish them only after confirming that HTTP and HTTPS reach Caddy over IPv6 (for example curl -6 http://<domain>/), because ACME validation prefers IPv6 and fails when an AAAA record leads elsewhere")
			break
		}
	}
	return advisories
}

func renderIngressDNS(w io.Writer, view ingressDNSView) {
	ui.PrintHeader(w, view.Environment)
	ui.PrintSection(w, "Ingress hosts")
	hosts := ui.NewTable(w)
	hosts.SetHeaders("NAME", "POOL", "IPV4", "IPV6", "STATIC IPV4")
	for _, host := range view.Hosts {
		static := "no"
		if host.StaticIPv4 {
			static = "yes"
		}
		hosts.AddRow(host.Name, host.Pool, ui.Dash(host.IPv4), ui.Dash(host.IPv6), static)
	}
	ui.RenderTable(w, hosts)

	ui.PrintSection(w, "Records")
	if len(view.Records) == 0 {
		ui.PrintNotice(w, "no ingress domains")
	} else {
		renderDNSRecords(w, view.Records)
	}

	if view.OnDemand != nil {
		ui.PrintSection(w, "On-demand TLS (service "+view.OnDemand.Service+")")
		if len(view.OnDemand.TargetRecords) > 0 {
			ui.PrintNotice(w, "Your CNAME target:")
			renderDNSRecords(w, view.OnDemand.TargetRecords)
		}
		ui.PrintNotice(w, "Customer subdomain, such as shop.customer.com:")
		renderDNSRecords(w, view.OnDemand.CustomerSubdomain)
		ui.PrintNotice(w, "Customer apex, such as customer.com (a CNAME is not allowed at the apex; ALIAS or flattening to the CNAME target also works where the DNS host supports it):")
		renderDNSRecords(w, view.OnDemand.CustomerApex)
	}

	if len(view.Advisories) > 0 {
		ui.PrintSection(w, "Notes")
		for _, advisory := range view.Advisories {
			ui.PrintWarn(w, "- "+advisory)
		}
	}
}

func renderDNSRecords(w io.Writer, records []ingressDNSRecord) {
	table := ui.NewTable(w)
	table.SetHeaders("NAME", "TYPE", "VALUE", "NOTES")
	for _, record := range records {
		var notes []string
		if record.Kind != "" && record.Kind != "domain" {
			notes = append(notes, record.Kind)
		}
		if record.Optional {
			notes = append(notes, "optional")
		}
		table.AddRow(record.Name, record.Type, record.Value, ui.Dash(strings.Join(notes, ", ")))
	}
	ui.RenderTable(w, table)
}
