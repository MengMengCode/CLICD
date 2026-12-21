# Networking and Routing

CLICD provides NAT4 port mapping, random available ports, public IPv4 assignment, IPv6 status checks, and IPv6 assignment. During container creation, you can use NAT only, public IPv4 only, IPv6 only, or a mixed network setup.

## NAT4

NAT4 forwards host ports to container internal ports. Common uses include:

- Forwarding SSH.
- Exposing web services.
- Assigning fixed external ports to sub-users.

Port mappings include:

| Field | Description |
| --- | --- |
| Name | A purpose label such as `ssh` or `web`. |
| Protocol | `tcp` or `udp`. |
| External port | The host port exposed to the outside. |
| Internal port | The service port inside the container. |

When creating multiple LXC NAT4 containers, enable **Consecutive private IPv4 addresses** in **Network configuration**. You can specify a preferred starting address. CLICD reserves a contiguous block in request order before queuing the containers. If any addresses are occupied, it looks for the next complete block and reports the conflicts it encountered.

This feature uses dnsmasq reservations on `lxcbr0`. The CLICD installer configures the reservation file. If containers are running during an upgrade, restart `lxc-net` during a maintenance window to load the configuration. On hosts with custom DHCP, add `dhcp-hostsfile=/etc/dnsmasq.d-available/clicd-lxc.hosts` to the bridge's dnsmasq configuration and restart that DHCP service.

## IPv6

IPv6 assignment requires the host to have a routable IPv6 prefix, plus correct routing, neighbor discovery, or proxy configuration.

```http
GET /api/v1/ipv6/status
POST /api/v1/containers/{id}/ipv6
```

If the host has no public IPv6 or the upstream network is not routing the prefix correctly, assigned addresses will not be reachable from the public internet.

### Choosing IPv6 addresses for LXC

IPv6 NAT is off by default. Administrators can enable it under **Settings → IPv6 NAT** or **Routing → LXC IPv6 NAT**. When creating one or more LXC containers, choose whether to assign a dedicated public IPv6 address in **Network configuration**. No YAML changes or environment variables are required.

| Selection at creation | Network behavior |
| --- | --- |
| Leave dedicated public IPv6 unchecked (default) | If IPv6 NAT is enabled and available, a container on the standard `lxcbr0` bridge gets a private IPv6 address (ULA). It shares the host's public IPv6 address for outbound connections and uses port mappings for inbound services. |
| Select dedicated public IPv6 | The host needs a public prefix with available addresses. Choose **Auto assign** or **Specify addresses**. Inbound and outbound connections use the container's public address directly. A failed connectivity check does not trigger NAT66 fallback. |

Direct connectivity requires the upstream network to route the prefix and allow the assigned source addresses. A host with only a single public `/128` can share that address through IPv6 NAT.

For existing containers with both a ULA and a public IPv6 address, CLICD keeps the ULA and its port mappings. Removing the last public IPv6 address restores IPv6 NAT if it is still enabled and available on the host.

After an upgrade, CLICD removes exact matches for its legacy `MASQUERADE` rule with the container's public IPv6 `/128` as the source and the corresponding uplink as the output interface. Other rules are preserved. Use a new IPv6 connection to verify the source address.

### KVM public IPv6 egress

KVM guests continue to use the host's IPv6 for egress by default. If the upstream routes and permits the guest's assigned public IPv6 address, set `CLICD_KVM_IPV6_NAT66=0` in the `clicd` service environment to preserve the guest's source address. This applies to the host's KVM guests, not to IPv4 or LXC NAT. Leave the setting unset or use `1` to keep the previous behavior.

On systemd:

1. Put `Environment=CLICD_KVM_IPV6_NAT66=0` in the `[Service]` section of a drop-in.
2. If `/etc/clicd/network.env` exists, check it for a conflicting `CLICD_KVM_IPV6_NAT66` assignment. The service reads this file via `EnvironmentFile=`, whose values take precedence over `Environment=` in the drop-in. Remove only the conflicting assignment, leaving the other settings unchanged.
3. Run `sudo systemctl daemon-reload`, then `sudo systemctl restart clicd`.

When switching an existing host to routed egress, inspect `ip6tables -t nat -S POSTROUTING` after restarting. CLICD does not remove existing untagged `MASQUERADE` rules in routed mode because they may belong to the administrator. Remove only confirmed obsolete rules for the guests switching to routed egress and update any persistent firewall configuration that restores them. Verify with a new IPv6 connection, since existing connections may retain their old translation.

Leading and trailing whitespace in the setting is ignored. A non-empty invalid value triggers a one-time warning in the CLICD log and leaves NAT66 enabled.

## Public IPv4

Public IPv4 assignment selects from public IPv4 addresses detected on the host, or from `public_ipv4s` specified through the API. Creation fields include:

| Field | Description |
| --- | --- |
| `assign_nat` | Whether to enable NAT port mappings. |
| `assign_ipv4` | Whether to assign public IPv4. |
| `ipv4_count` | Number of public IPv4 addresses to allocate automatically. |
| `public_ipv4s` | Explicit public IPv4 address list. |
| `assign_ipv6` | Set to `true` to request a dedicated public IPv6 address. |
| `ipv6_count` | Number of public IPv6 addresses to allocate automatically. |
| `ipv6_addresses` | List of public IPv6 addresses to assign manually. |

Public address pool APIs:

```http
GET /api/v1/routing
PUT /api/v1/routing
POST /api/v1/routing/ipv4-scan
```

## Routing Status

```http
GET /api/v1/routing
```

This endpoint shows runtime status for NAT, IPv4, IPv6, and port capacity.
