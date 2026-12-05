package ingress

import (
	"fmt"
	"sort"
	"strings"

	"github.com/watzon/ship/internal/config"
	"github.com/watzon/ship/internal/scheduler"
)

const (
	defaultProxyTryDurationSeconds         = 5
	defaultProxyPassiveFailDurationSeconds = 30
	defaultProxyPassiveMaxFails            = 1
	defaultProxyUnhealthyStatus            = "5xx"
	defaultRedirectCode                    = 308
)

// OnDemandAskAddress is Caddy's loopback listener that proxies on-demand TLS
// ask requests to the app. Ship never publishes this port.
const OnDemandAskAddress = "127.0.0.1:5455"

type Upstream struct {
	Service string
	Host    string
	Port    int
}

type Replica struct {
	Service string
	Host    string
	Port    int
}

// onDemandSettings is the on-demand TLS setup of an environment: the
// service that serves the catch-all site and the ask endpoint.
type onDemandSettings struct {
	service string
	ask     config.OnDemandTLSAsk
}

// onDemandTLS reports the on-demand TLS settings. It is active only when a
// service enables ingress.on_demand and the ask service and path are set, so
// Ship never emits an on-demand site that Caddy would serve without asking.
func onDemandTLS(cfg *config.Config) (onDemandSettings, bool) {
	ask, active := cfg.ActiveOnDemandTLSAsk()
	if !active {
		return onDemandSettings{}, false
	}
	return onDemandSettings{service: cfg.OnDemandTLSService(), ask: ask}, true
}

// proxiedService reports whether Caddy proxies to the service: it has public
// sites, or it answers on-demand TLS asks.
func proxiedService(cfg *config.Config, name string) bool {
	svc, ok := cfg.Services[name]
	if !ok || len(svc.Ports) == 0 {
		return false
	}
	if svc.Ingress.HasSites() {
		return true
	}
	od, active := onDemandTLS(cfg)
	return active && od.ask.Service == name
}

// siteTLS is how a site block gets its certificates.
type siteTLS int

const (
	siteTLSDefault siteTLS = iota
	siteTLSOnDemand
	siteTLSDNS
)

type siteBlock struct {
	service   string
	addresses []string
	tls       siteTLS
}

// siteBlocks lists public sites in emit order: exact domains, wildcard
// domains, then the on-demand catch-all. Addresses keep the configured
// spelling. Wildcard sites exist only while DNS-01 or on-demand TLS is
// active, and use DNS-01 when both are; the catch-all needs on-demand TLS.
func siteBlocks(cfg *config.Config) []siteBlock {
	_, active := onDemandTLS(cfg)
	_, dnsActive := cfg.ActiveDNSChallenge()
	wildcardTLS := siteTLSOnDemand
	if dnsActive {
		wildcardTLS = siteTLSDNS
	}
	var exact, wildcard, catchAll []siteBlock
	for _, name := range sortedServiceNames(cfg) {
		ing := cfg.Services[name].Ingress
		if !ing.HasSites() {
			continue
		}
		var exactDomains, wildcardDomains []string
		for _, domain := range ing.Domains {
			if config.IsWildcardDomain(domain) {
				wildcardDomains = append(wildcardDomains, domain)
			} else {
				exactDomains = append(exactDomains, domain)
			}
		}
		sort.Strings(exactDomains)
		sort.Strings(wildcardDomains)
		if len(exactDomains) > 0 {
			exact = append(exact, siteBlock{service: name, addresses: exactDomains})
		}
		if len(wildcardDomains) > 0 && (active || dnsActive) {
			wildcard = append(wildcard, siteBlock{service: name, addresses: wildcardDomains, tls: wildcardTLS})
		}
		if active && ing.OnDemandEnabled() {
			catchAll = append(catchAll, siteBlock{service: name, addresses: []string{"https://"}, tls: siteTLSOnDemand})
		}
	}
	return append(append(exact, wildcard...), catchAll...)
}

func sortedServiceNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// writeSiteHeader opens a public site block: on-demand or DNS-01
// certificates when needed, and a 404 for the ask path so the internet
// cannot reach it.
func writeSiteHeader(b *strings.Builder, cfg *config.Config, site siteBlock) {
	fmt.Fprintf(b, "%s {\n", strings.Join(site.addresses, ", "))
	switch site.tls {
	case siteTLSOnDemand:
		b.WriteString("  tls {\n")
		b.WriteString("    on_demand\n")
		b.WriteString("  }\n")
	case siteTLSDNS:
		b.WriteString("  tls {\n")
		fmt.Fprintf(b, "    %s\n", dnsDirective(cfg))
		b.WriteString("  }\n")
	}
	if od, active := onDemandTLS(cfg); active {
		askPath := strings.TrimRight(od.ask.Path, "/")
		fmt.Fprintf(b, "  @ask path %s %s/*\n", askPath, askPath)
		b.WriteString("  respond @ask 404\n")
	}
}

// dnsDirective is the tls "dns" line for the DNS-01 provider. A provider
// with one variable gets it as the argument, read from Caddy's environment
// so the secret never appears in the Caddyfile. Other providers read their
// variables from the environment themselves.
func dnsDirective(cfg *config.Config) string {
	dns, _ := cfg.ActiveDNSChallenge()
	directive := "dns " + dns.Provider
	if env := dns.SecretEnv(); len(env) == 1 {
		directive += " {env." + env[0].Key + "}"
	}
	return directive
}

// writeAskSite emits the loopback site that Caddy's on-demand ask URL
// points at. It adds the ask token from Caddy's environment, so the token
// never appears in the Caddyfile.
func writeAskSite(b *strings.Builder, cfg *config.Config, upstreams map[string][]Upstream) {
	od, active := onDemandTLS(cfg)
	if !active || len(upstreams[od.ask.Service]) == 0 {
		return
	}
	fmt.Fprintf(b, "http://%s {\n", OnDemandAskAddress)
	b.WriteString("  bind 127.0.0.1\n")
	writeReverseProxy(b, cfg.Services[od.ask.Service], upstreams[od.ask.Service], strings.TrimSpace(od.ask.TokenSecret))
	b.WriteString("}\n\n")
}

// writeReverseProxy proxies to upstreams. A non-empty tokenEnv adds the ask
// token header, read from that variable in Caddy's environment.
func writeReverseProxy(b *strings.Builder, svc config.Service, upstreams []Upstream, tokenEnv string) {
	b.WriteString("  reverse_proxy")
	for _, upstream := range upstreams {
		fmt.Fprintf(b, " %s:%d", upstream.Host, upstream.Port)
	}
	b.WriteString(" {\n")
	b.WriteString("    lb_policy round_robin\n")
	if tokenEnv != "" {
		fmt.Fprintf(b, "    header_up X-Ship-Ask-Token {env.%s}\n", tokenEnv)
	}
	writeProxyHealth(b, svc)
	b.WriteString("  }\n")
}

type redirectBlock struct {
	Service string
	From    []string
	To      string
	Code    int
}

func GenerateCaddyfile(cfg *config.Config, hosts []scheduler.Host, placements []scheduler.Placement) string {
	ingressHosts := HostsFor(cfg, hosts, placements)
	return GenerateCaddyfileFromReplicas(cfg, ReplicasFromPlacements(cfg, placements, ingressHosts))
}

func ReplicasFromPlacements(cfg *config.Config, placements []scheduler.Placement, ingressHosts []scheduler.Host) []Replica {
	dockerUpstream := dockerUpstreamServices(cfg, placements, ingressHosts)
	var replicas []Replica
	for _, placement := range placements {
		if !proxiedService(cfg, placement.Service) {
			continue
		}
		svc := cfg.Services[placement.Service]
		replicas = append(replicas, Replica{
			Service: placement.Service,
			Host:    upstreamHost(placement, dockerUpstream[placement.Service]),
			Port:    svc.Ports[0],
		})
	}
	return replicas
}

func dockerUpstreamServices(cfg *config.Config, placements []scheduler.Placement, ingressHosts []scheduler.Host) map[string]bool {
	coLocated := ingressHostNames(ingressHosts)
	hostsByService := map[string]map[string]struct{}{}
	for _, placement := range placements {
		if !proxiedService(cfg, placement.Service) {
			continue
		}
		if hostsByService[placement.Service] == nil {
			hostsByService[placement.Service] = map[string]struct{}{}
		}
		hostsByService[placement.Service][placement.Host.Name] = struct{}{}
	}
	out := map[string]bool{}
	for serviceName, hostNames := range hostsByService {
		if len(hostNames) != 1 {
			continue
		}
		var hostName string
		for name := range hostNames {
			hostName = name
		}
		if _, ok := coLocated[hostName]; ok {
			out[serviceName] = true
		}
	}
	return out
}

func ingressHostNames(hosts []scheduler.Host) map[string]struct{} {
	names := make(map[string]struct{}, len(hosts))
	for _, host := range hosts {
		names[host.Name] = struct{}{}
	}
	return names
}

func upstreamHost(placement scheduler.Placement, useDocker bool) string {
	if useDocker {
		return placement.Service
	}
	return placement.Host.ContactTarget()
}

func GenerateCaddyfileFromReplicas(cfg *config.Config, replicas []Replica) string {
	upstreams := collectUpstreams(cfg, replicas)
	var b strings.Builder
	writeAskSite(&b, cfg, upstreams)
	for _, site := range siteBlocks(cfg) {
		if len(upstreams[site.service]) == 0 {
			continue
		}
		svc := cfg.Services[site.service]
		writeSiteHeader(&b, cfg, site)
		b.WriteString("  encode zstd gzip\n")
		if svc.Health.HTTP != "" {
			b.WriteString("  handle /_ship/health {\n")
			b.WriteString("    respond \"ok\" 200\n")
			b.WriteString("  }\n")
		}
		writeReverseProxy(&b, svc, upstreams[site.service], "")
		b.WriteString("}\n\n")
	}
	writeRedirects(&b, cfg)
	return withGlobalOptions(cfg, b.String())
}

func collectUpstreams(cfg *config.Config, replicas []Replica) map[string][]Upstream {
	upstreams := map[string][]Upstream{}
	for _, replica := range replicas {
		if !proxiedService(cfg, replica.Service) {
			continue
		}
		port := replica.Port
		if port == 0 {
			port = cfg.Services[replica.Service].Ports[0]
		}
		upstreams[replica.Service] = append(upstreams[replica.Service], Upstream{
			Service: replica.Service,
			Host:    replica.Host,
			Port:    port,
		})
	}
	for serviceName := range upstreams {
		sort.Slice(upstreams[serviceName], func(i, j int) bool {
			if upstreams[serviceName][i].Host != upstreams[serviceName][j].Host {
				return upstreams[serviceName][i].Host < upstreams[serviceName][j].Host
			}
			return upstreams[serviceName][i].Port < upstreams[serviceName][j].Port
		})
	}
	return upstreams
}

// writeGlobalOptions emits Caddy's global options block, or nothing when no
// global option is configured. It never emits the deprecated on_demand_tls
// interval and burst options; the ask endpoint does the rate limiting.
func writeGlobalOptions(b *strings.Builder, cfg *config.Config) {
	email := strings.TrimSpace(cfg.Ingress.Caddy.Email)
	od, active := onDemandTLS(cfg)
	if email == "" && !active {
		return
	}
	b.WriteString("{\n")
	if email != "" {
		fmt.Fprintf(b, "\temail %s\n", email)
	}
	if active {
		b.WriteString("\ton_demand_tls {\n")
		fmt.Fprintf(b, "\t\task http://%s%s\n", OnDemandAskAddress, od.ask.Path)
		b.WriteString("\t}\n")
	}
	b.WriteString("}\n\n")
}

// withGlobalOptions prefixes the site blocks in body with the global options
// block. A Caddyfile without site blocks is empty.
func withGlobalOptions(cfg *config.Config, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	var b strings.Builder
	writeGlobalOptions(&b, cfg)
	b.WriteString(body)
	b.WriteString("\n")
	return b.String()
}

func writeRedirects(b *strings.Builder, cfg *config.Config) {
	redirects := redirectBlocks(cfg)
	for _, redirect := range redirects {
		fmt.Fprintf(b, "%s {\n", strings.Join(redirect.From, ", "))
		fmt.Fprintf(b, "  redir %s %d\n", redirect.To, redirect.Code)
		b.WriteString("}\n\n")
	}
}

func redirectBlocks(cfg *config.Config) []redirectBlock {
	var out []redirectBlock
	serviceNames := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		serviceNames = append(serviceNames, name)
	}
	sort.Strings(serviceNames)
	for _, serviceName := range serviceNames {
		svc := cfg.Services[serviceName]
		if svc.Ingress == nil {
			continue
		}
		for _, redirect := range svc.Ingress.Redirects {
			from := compactStrings(redirect.From)
			if len(from) == 0 || strings.TrimSpace(redirect.To) == "" {
				continue
			}
			sort.Strings(from)
			code := redirect.Code
			if code == 0 {
				code = defaultRedirectCode
			}
			out = append(out, redirectBlock{
				Service: serviceName,
				From:    from,
				To:      redirectTarget(redirect),
				Code:    code,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].From[0] != out[j].From[0] {
			return out[i].From[0] < out[j].From[0]
		}
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].To < out[j].To
	})
	return out
}

func redirectTarget(redirect config.IngressRedirect) string {
	target := strings.TrimSpace(redirect.To)
	if redirect.PreserveURI != nil && !*redirect.PreserveURI {
		return target
	}
	if strings.Contains(target, "{uri}") {
		return target
	}
	return strings.TrimRight(target, "/") + "{uri}"
}

func compactStrings(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func writeProxyHealth(b *strings.Builder, svc config.Service) {
	if !proxyHealthEnabled(svc) {
		return
	}
	health := svc.Ingress.Health
	if seconds := durationSeconds(health.TryDurationSeconds, defaultProxyTryDurationSeconds); seconds > 0 {
		fmt.Fprintf(b, "    lb_try_duration %ds\n", seconds)
	}
	if seconds := durationSeconds(health.PassiveFailDurationSeconds, defaultProxyPassiveFailDurationSeconds); seconds > 0 {
		fmt.Fprintf(b, "    fail_duration %ds\n", seconds)
	}
	if maxFails := intDefault(health.PassiveMaxFails, defaultProxyPassiveMaxFails); maxFails > 0 {
		fmt.Fprintf(b, "    max_fails %d\n", maxFails)
	}
	statuses := health.UnhealthyStatus
	if len(statuses) == 0 {
		statuses = []string{defaultProxyUnhealthyStatus}
	}
	fmt.Fprintf(b, "    unhealthy_status %s\n", strings.Join(statuses, " "))
	path := strings.TrimSpace(health.Path)
	if path == "" {
		path = strings.TrimSpace(svc.Health.HTTP)
	}
	if path == "" {
		return
	}
	fmt.Fprintf(b, "    health_uri %s\n", path)
	if health.IntervalSeconds > 0 {
		fmt.Fprintf(b, "    health_interval %ds\n", health.IntervalSeconds)
	}
	if health.TimeoutSeconds > 0 {
		fmt.Fprintf(b, "    health_timeout %ds\n", health.TimeoutSeconds)
	}
	if health.Passes > 0 {
		fmt.Fprintf(b, "    health_passes %d\n", health.Passes)
	}
	if health.Fails > 0 {
		fmt.Fprintf(b, "    health_fails %d\n", health.Fails)
	}
}

func proxyHealthEnabled(svc config.Service) bool {
	if svc.Ingress == nil {
		return false
	}
	if svc.Ingress.Health.Enabled != nil {
		return *svc.Ingress.Health.Enabled
	}
	return true
}

func durationSeconds(configured, fallback int) int {
	if configured > 0 {
		return configured
	}
	return fallback
}

func intDefault(configured, fallback int) int {
	if configured > 0 {
		return configured
	}
	return fallback
}

func GenerateMaintenanceCaddyfile(cfg *config.Config, message string) string {
	return GenerateMaintenanceCaddyfileFromReplicas(cfg, message, nil)
}

// GenerateMaintenanceCaddyfileFromReplicas answers every public site with a
// 503 page. It keeps the on-demand TLS setup, including the ask site when
// the ask service has replicas, so issued certificates stay in use.
func GenerateMaintenanceCaddyfileFromReplicas(cfg *config.Config, message string, replicas []Replica) string {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Service temporarily unavailable for maintenance."
	}
	var b strings.Builder
	writeAskSite(&b, cfg, collectUpstreams(cfg, replicas))
	for _, site := range siteBlocks(cfg) {
		writeSiteHeader(&b, cfg, site)
		b.WriteString("  encode zstd gzip\n")
		b.WriteString("  header Cache-Control \"no-store\"\n")
		fmt.Fprintf(&b, "  respond %q 503\n", message)
		b.WriteString("}\n\n")
	}
	return withGlobalOptions(cfg, b.String())
}

func HostsForEnvironment(cfg *config.Config, env config.Environment, placements []scheduler.Placement) []scheduler.Host {
	return HostsFor(cfg, scheduler.HostsForEnvironment(env), placements)
}

func HostsFor(cfg *config.Config, hosts []scheduler.Host, placements []scheduler.Placement) []scheduler.Host {
	var dedicated []scheduler.Host
	for _, host := range hosts {
		if host.Pool == "ingress" {
			dedicated = append(dedicated, host)
		}
	}
	if len(dedicated) > 0 {
		return dedicated
	}

	byName := map[string]scheduler.Host{}
	for _, placement := range placements {
		if !cfg.Services[placement.Service].Ingress.HasSites() {
			continue
		}
		byName[placement.Host.Name] = placement.Host
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	fallback := make([]scheduler.Host, 0, len(names))
	for _, name := range names {
		fallback = append(fallback, byName[name])
	}
	return fallback
}
