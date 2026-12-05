# Hetzner Cloud

Configure `environments.<env>.provider.hetzner`.

## Example

```yaml
environments:
  production:
    provider:
      hetzner:
        location: hel1
        server_type: cx23
        image: ubuntu-24.04
        ssh_allowed_cidrs: [203.0.113.0/24]
        ssh_keys:
          - ship-key
```

Hetzner provisioning manages a private network and firewall by default. Use `ssh_firewall: external` if you manage SSH access outside Ship, or set explicit `ssh_allowed_cidrs` for Ship-managed SSH rules.

## Stable ingress IP (Primary IPs)

A server's public address normally changes when the server is replaced. Apex `A` records, including those your customers add for custom domains, cannot follow a CNAME, so the ingress host needs an address that survives reprovisioning. Create Primary IPs in the Hetzner console or with `hcloud primary-ip create`, then pin them:

```yaml
environments:
  production:
    provider:
      hetzner:
        location: hel1
        server_type: cx23
        image: ubuntu-24.04
        ssh_allowed_cidrs: [203.0.113.0/24]
        primary_ipv4: ingress-v4      # ID, name, or address
        primary_ipv6: ingress-v6      # ID, name, address, or its /64 network
        primary_ip_pool: ingress      # needed when the environment has several hosts
    hosts:
      pools:
        ingress:
          count: 1
        web:
          count: 2
```

- `primary_ipv4` and `primary_ipv6` accept a numeric Primary IP ID, a name, or an address. An all-digits value is an ID. An IPv6 address matches the Primary IP whose /64 network contains it. Ship compares addresses canonically and keeps the spelling you wrote.
- A Primary IP is assigned to one server at a time. Set `primary_ip_pool` to a pool with exactly one host; without it, the environment must have a single host. Ship refuses other layouts.
- When Ship creates the host, it attaches the Primary IPs through `public_net` in the server create request. Before it changes anything, `ship provision apply` checks that each Primary IP exists, has the right type (`ipv4` or `ipv6`), is in the server's location, and is not assigned to another server. If the host already exists, it must already hold the Primary IP: Hetzner assigns Primary IPs only to powered-off servers, so Ship does not move one onto a running server.
- Ship turns off the Primary IP's `auto_delete` before it attaches it, and also when an existing server already holds it, so deleting the server (`ship provision decommission`, or in the console) leaves the address unassigned. The next `ship provision apply` attaches it to the new server. A Primary IP that Hetzner created with a server has `auto_delete` on until Ship runs `provision apply` with it pinned, so apply once before you delete the server.
- `ship migrate` creates the replacement while the old server still holds the Primary IP, so it fails for a host with a pinned Primary IP. Delete the old server and run `ship provision apply` instead.

Run [`ship ingress dns ENV`](../../deploy-and-operate.md#dns-records-for-ingress) to print the records that point at the ingress host.


## Credentials

Set `HCLOUD_TOKEN`.

[← All providers](README.md) · [Configuration overview](../README.md)
