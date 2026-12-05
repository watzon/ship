package config

import (
	"strings"
	"testing"
)

const onDemandYAML = `project: x
registry: ghcr.io/acme/x

ingress:
  caddy:
    email: ops@platform.com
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
    ingress:
      caddy:
        on_demand_tls:
          ask:
            token_secret: SHIP_TLS_ASK_TOKEN
    hosts:
      pools:
        web:
          count: 1
  staging:
    provider:
      hetzner:
        location: ash
        server_type: cpx31
        image: ubuntu-24.04
        ssh_allowed_cidrs: [0.0.0.0/0]
    ingress:
      caddy:
        on_demand_tls:
          ask:
            path: /staging/ask
    hosts:
      pools:
        web:
          count: 1
    services:
      web:
        ingress:
          on_demand: false

services:
  web:
    image:
      ref: ghcr.io/acme/x:web
    pool: web
    scale: 1
    ports: [8080]
    ingress:
      domains:
        - platform.com
        - "*.Platform.com"
      on_demand: true
`

func TestOnDemandTLSParsesAndMergesPerEnvironment(t *testing.T) {
	cfg, err := loadConfigText(t, onDemandYAML)
	if err == nil {
		t.Fatal("staging disables on_demand but keeps a wildcard domain; want a validation error")
	}
	if !strings.Contains(err.Error(), `environment "staging" service "web" ingress.domains[1] wildcard "*.Platform.com" requires ingress.on_demand: true`) {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), `environment "production"`) {
		t.Fatalf("production is valid: %v", err)
	}

	text := strings.Replace(onDemandYAML, "    services:\n      web:\n        ingress:\n          on_demand: false\n", "    services:\n      web:\n        ingress:\n          domains: [staging.platform.com]\n          on_demand: false\n", 1)
	cfg, err = loadConfigText(t, text)
	if err != nil {
		t.Fatal(err)
	}
	prod, _, err := cfg.ResolveEnvironment("production")
	if err != nil {
		t.Fatal(err)
	}
	want := OnDemandTLSAsk{Service: "web", Path: "/_fletch/tls/ask", TokenSecret: "SHIP_TLS_ASK_TOKEN"}
	if got := prod.Ingress.Caddy.OnDemandTLS.Ask; got != want {
		t.Fatalf("production ask = %+v, want %+v", got, want)
	}
	if prod.Ingress.Caddy.Email != "ops@platform.com" || prod.OnDemandTLSService() != "web" {
		t.Fatalf("production caddy = %+v, on-demand service %q", prod.Ingress.Caddy, prod.OnDemandTLSService())
	}
	if got := prod.Services["web"].Ingress.Domains[1]; got != "*.Platform.com" {
		t.Fatalf("wildcard spelling rewritten: %q", got)
	}
	staging, _, err := cfg.ResolveEnvironment("staging")
	if err != nil {
		t.Fatal(err)
	}
	want = OnDemandTLSAsk{Service: "web", Path: "/staging/ask"}
	if got := staging.Ingress.Caddy.OnDemandTLS.Ask; got != want {
		t.Fatalf("staging ask = %+v, want %+v", got, want)
	}
	if staging.Services["web"].Ingress.OnDemandEnabled() || staging.OnDemandTLSService() != "" {
		t.Fatal("staging on_demand: false must override the root true")
	}
}

func TestOnDemandEnvironmentCanEnableOverRootDefault(t *testing.T) {
	on := true
	base := &Ingress{Domains: []string{"example.com"}}
	merged := mergeIngressPtr(base, &Ingress{OnDemand: &on})
	if !merged.OnDemandEnabled() || len(merged.Domains) != 1 {
		t.Fatalf("merged = %+v", merged)
	}
	if base.OnDemand != nil {
		t.Fatal("merge mutated the base ingress")
	}
	if kept := mergeIngressPtr(merged, &Ingress{}); !kept.OnDemandEnabled() {
		t.Fatal("an override without on_demand must keep the base value")
	}
}

func onDemandValidationConfig(mutate func(*Config)) *Config {
	on := true
	cfg := ingressDomainTestConfig(map[string]Service{
		"web": {Pool: "web", Scale: 1, Ports: []int{8080}, Image: ImageSpec{Ref: "ghcr.io/acme/x:web"}, Ingress: &Ingress{
			Domains:  []string{"platform.com", "*.platform.com"},
			OnDemand: &on,
		}},
	})
	cfg.Ingress.Caddy.OnDemandTLS.Ask = OnDemandTLSAsk{Service: "web", Path: "/_fletch/tls/ask", TokenSecret: "SHIP_TLS_ASK_TOKEN"}
	if mutate != nil {
		mutate(cfg)
	}
	return cfg
}

func setService(cfg *Config, name string, mutate func(*Service)) {
	svc := cfg.Services[name]
	mutate(&svc)
	cfg.Services[name] = svc
}

func TestValidateOnDemandTLS(t *testing.T) {
	on := true
	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{name: "valid"},
		{name: "valid without token", mutate: func(c *Config) { c.Ingress.Caddy.OnDemandTLS.Ask.TokenSecret = "" }},
		{name: "valid on-demand only, no domains", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) { s.Ingress.Domains = nil })
		}},
		{name: "valid ask on sibling service with same topology", mutate: func(c *Config) {
			c.Services["ask"] = Service{Pool: "web", Scale: 1, Ports: []int{7000}, Image: ImageSpec{Ref: "ghcr.io/acme/x:ask"}}
			c.Ingress.Caddy.OnDemandTLS.Ask.Service = "ask"
		}},
		{name: "valid ask config without any on-demand service", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) { s.Ingress = &Ingress{Domains: []string{"platform.com"}} })
		}},
		{name: "on_demand without ask", mutate: func(c *Config) { c.Ingress.Caddy.OnDemandTLS.Ask = OnDemandTLSAsk{} },
			want: "ingress.on_demand requires ingress.caddy.on_demand_tls.ask.service and ask.path"},
		{name: "on_demand without ask path", mutate: func(c *Config) { c.Ingress.Caddy.OnDemandTLS.Ask.Path = "" },
			want: "requires ingress.caddy.on_demand_tls.ask.service and ask.path"},
		{name: "on_demand without ask service", mutate: func(c *Config) { c.Ingress.Caddy.OnDemandTLS.Ask.Service = "" },
			want: "requires ingress.caddy.on_demand_tls.ask.service and ask.path"},
		{name: "ask service missing", mutate: func(c *Config) { c.Ingress.Caddy.OnDemandTLS.Ask.Service = "nope" },
			want: `ask.service "nope" is not a service in this environment`},
		{name: "ask service without ports", mutate: func(c *Config) {
			c.Services["ask"] = Service{Pool: "web", Scale: 1, Image: ImageSpec{Ref: "ghcr.io/acme/x:ask"}}
			c.Ingress.Caddy.OnDemandTLS.Ask.Service = "ask"
		}, want: `ask.service "ask" must define ports`},
		{name: "ask service on other topology", mutate: func(c *Config) {
			c.Services["ask"] = Service{Pool: "web", Scale: 2, Ports: []int{7000}, Image: ImageSpec{Ref: "ghcr.io/acme/x:ask"}}
			c.Ingress.Caddy.OnDemandTLS.Ask.Service = "ask"
		}, want: `must be the on-demand service "web" or run in the same pool with the same scale`},
		{name: "two on-demand services", mutate: func(c *Config) {
			c.Services["admin"] = Service{Pool: "web", Scale: 1, Ports: []int{9000}, Image: ImageSpec{Ref: "ghcr.io/acme/x:admin"}, Ingress: &Ingress{OnDemand: &on}}
		}, want: "services admin, web all set ingress.on_demand"},
		{name: "wildcard without on_demand", mutate: func(c *Config) {
			c.Services["admin"] = Service{Pool: "web", Scale: 1, Ports: []int{9000}, Image: ImageSpec{Ref: "ghcr.io/acme/x:admin"}, Ingress: &Ingress{Domains: []string{"*.Admin.example"}}}
		}, want: `service "admin" ingress.domains[0] wildcard "*.Admin.example" requires ingress.on_demand: true`},
		{name: "wildcard in redirect", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) {
				s.Ingress.Redirects = []IngressRedirect{{From: []string{"*.old.example"}, To: "https://platform.com"}}
			})
		}, want: `"*.old.example" cannot contain a wildcard`},
		{name: "duplicate wildcard by case and dot", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) { s.Ingress.Domains = append(s.Ingress.Domains, "*.PLATFORM.com.") })
		}, want: `duplicates domain "*.PLATFORM.com."`},
		{name: "multiple ingress hosts", mutate: func(c *Config) {
			env := c.Environments["production"]
			env.Hosts.Pools = map[string]Pool{"web": {Count: 2}}
			c.Environments["production"] = env
			setService(c, "web", func(s *Service) { s.Scale = 2 })
		}, want: "needs a single ingress host, but this environment has 2; on-demand TLS across several ingress hosts needs shared certificate storage, which Ship does not support yet"},
		{name: "multiple dedicated ingress hosts", mutate: func(c *Config) {
			env := c.Environments["production"]
			env.Hosts.Pools = map[string]Pool{"web": {Count: 1}, "ingress": {Count: 2}}
			c.Environments["production"] = env
		}, want: "this environment has 2"},
		{name: "one dedicated ingress host with scaled app", mutate: func(c *Config) {
			env := c.Environments["production"]
			env.Hosts.Pools = map[string]Pool{"web": {Count: 3}, "ingress": {Count: 1}}
			c.Environments["production"] = env
			setService(c, "web", func(s *Service) { s.Scale = 3 })
			c.Services["ask"] = Service{Pool: "web", Scale: 3, Ports: []int{7000}, Image: ImageSpec{Ref: "ghcr.io/acme/x:ask"}}
		}},
		{name: "scale above pool size still one host", mutate: func(c *Config) {
			setService(c, "web", func(s *Service) { s.Scale = 3 })
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := onDemandValidationConfig(tt.mutate).Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestValidateWildcardDomainSyntax(t *testing.T) {
	tests := []struct {
		domain string
		want   string
	}{
		{"*.platform.com", ""},
		{"*.Platform.COM.", ""},
		{"*.a.b.platform.com", ""},
		{"*", "wildcard"},
		{"*.", "wildcard"},
		{"*.*.platform.com", "wildcard"},
		{"a.*.platform.com", "wildcard"},
		{"*platform.com", "wildcard"},
		{"**.platform.com", "wildcard"},
		{"*.com", "not a top-level domain"},
		{"*.127.0.0.1", "IP address"},
		{"*.[::1]", "wildcard"},
		{"*.platform.com:443", "port"},
		{"*. platform.com", "whitespace"},
		{"https://*.platform.com", "scheme"},
	}
	for _, tt := range tests {
		t.Run(tt.domain, func(t *testing.T) {
			err := onDemandValidationConfig(func(c *Config) {
				setService(c, "web", func(s *Service) { s.Ingress.Domains = []string{"platform.com", tt.domain} })
			}).Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestValidateOnDemandAskFields(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		token string
		want  string
	}{
		{name: "valid", path: "/_fletch/tls/ask", token: "SHIP_TLS_ASK_TOKEN"},
		{name: "relative path", path: "_fletch/tls/ask", want: "must start with '/'"},
		{name: "root", path: "/", want: "must name a path below '/'"},
		{name: "only slashes", path: "//", want: "must name a path below '/'"},
		{name: "ascii space", path: "/tls ask", want: "plain URL path"},
		{name: "unicode space", path: "/tls\u00a0ask", want: "plain URL path"},
		{name: "newline injection", path: "/ask\n}\n:80 {", want: "plain URL path"},
		{name: "control char", path: "/ask\x00", want: "plain URL path"},
		{name: "brace", path: "/ask{env.X}", want: "plain URL path"},
		{name: "quote", path: `/ask"`, want: "plain URL path"},
		{name: "hash", path: "/ask#x", want: "plain URL path"},
		{name: "glob", path: "/ask*", want: "plain URL path"},
		{name: "query", path: "/ask?x=1", want: "plain URL path"},
		{name: "token with space", path: "/ask", token: "SHIP TOKEN", want: "token_secret"},
		{name: "token with brace", path: "/ask", token: "TOKEN}", want: "token_secret"},
		{name: "token with dash", path: "/ask", token: "SHIP-TOKEN", want: "token_secret"},
		{name: "token leading digit", path: "/ask", token: "1TOKEN", want: "token_secret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ask := OnDemandTLSAsk{Service: "web", Path: tt.path, TokenSecret: tt.token}
			root := onDemandValidationConfig(func(c *Config) { c.Ingress.Caddy.OnDemandTLS.Ask = ask })
			env := onDemandValidationConfig(func(c *Config) {
				c.Ingress.Caddy.OnDemandTLS.Ask = OnDemandTLSAsk{Service: "web", Path: "/ok"}
				e := c.Environments["production"]
				e.Ingress.Caddy.OnDemandTLS.Ask = ask
				c.Environments["production"] = e
			})
			for where, cfg := range map[string]*Config{"root": root, "env": env} {
				err := cfg.Validate()
				if tt.want == "" {
					if err != nil {
						t.Fatalf("%s: unexpected error: %v", where, err)
					}
					continue
				}
				if err == nil || !strings.Contains(err.Error(), "on_demand_tls.ask") || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("%s: error = %v, want substring %q", where, err, tt.want)
				}
			}
		})
	}
}
