# mikrotik-gNMI

## Scope

A gNMI server for RouterOS. One agent runs in a [RouterOS container](https://help.mikrotik.com/docs/display/ROS/Container) and answers for many devices. It serves gNMI over TLS and translates each request into calls to the REST API of the device the request names.

It covers the parts of OpenConfig that map directly onto RouterOS. Anything that needs a complicated translation between the two (firewall, for example) is left out for now. Bridge VLANs and spanning tree are read-only.

## Requirements

Each device needs `www-ssl` enabled with a certificate that names the device, and a user for each person who calls the agent.

- The user's group needs the `read`, `rest-api` and **`api`** policies, plus `write` to use Set, `test` for gNOI Ping and Traceroute, and `reboot` for gNOI Reboot. A REST login also opens an internal API session. Without `api` the device answers `500 not allowed (9)`. A session that already exists keeps working for the inactivity timeout, so a missing `api` policy can look intermittent.
- `api` also lets that user log in to the binary API on port 8728. Restrict the user with `address=`, and restrict the `api` service with its own `address` list.
- A singleton resource such as `system/identity` cannot be changed with `PATCH`, which needs an item id and returns `400 missing or invalid resource identifier`. The client calls `POST system/identity/set` instead.
- RouterOS reports a missing policy as HTTP 500, not 403.

### Network placement

Run the agent where it can reach the management network and where only management hosts can reach it. A RouterOS container sits on its own veth, so allow the veth in the firewall to the management subnet and nothing more. The agent sees every caller's password in memory, so keep it off untrusted networks.

### DNS

The agent resolves target names with the resolver you give the container (`dns=` in RouterOS). That resolver must know your device names. A wildcard DNS record makes every typo resolve to some address; the allow list then refuses it with `PermissionDenied` instead of `NotFound`.

## Current state

- The agent serves gNMI Get, Set and Subscribe and gNOI System (Ping, Traceroute, Time, Reboot) over TLS. Bridge VLANs and spanning tree are read-only.
- With `METRICS_LISTEN` set, the agent exports eight `mikrotik_gnmi_` metrics. See [Agent metrics](#agent-metrics).
- With the sample gnmic configuration, a fleet exports about 70 `gnmi_` metric names. See [What /metrics shows](#what-metrics-shows). Device CPU is not exported. Interface descriptions and LLDP neighbours reach Prometheus as info series, and spanning tree state and topology-change counters as numbers.
- The monitoring figures were measured with gnmic 0.50.0 on RouterOS 7.25.


## Reference

### What it exposes

Read-only unless the last column says otherwise.

| OpenConfig path | RouterOS REST | Writable |
|---|---|---|
| `/system/state` (hostname, software-version, boot-time, up-time, current-datetime) | `system/identity`, `system/resource`, `system/clock` | `config/hostname` |
| `/system/clock` (timezone-name) | `system/clock` | `config/timezone-name` |
| `/system/memory/state` (physical, used, free) | `system/resource` | |
| `/system/mount-points/mount-point[name]` (flash and mounted disks: size, available, utilized, read-only) | `system/resource`, `disk` | |
| `/system/ntp` (enabled, servers, stratum and offset of the synchronised server) | `system/ntp/client` | `config/enabled`; `servers/server[address]` create and delete |
| `/system/dns/servers` | `ip/dns` | `server[address]` create and delete |
| `/system/dns/host-entries/host-entry[hostname]` (ipv4-address, ipv6-address, alias) | `ip/dns/static` | yes, including create and delete |
| `/system/logging/remote-servers/remote-server[host]` (host, remote-port, source-address) | `system/logging/action`, `system/logging` | |
| `/system/aaa/authentication/users/user` (username, role) | `user` | |
| `/components/component[name=chassis]` (description, model-name, mfg-name, part-no, serial-no, firmware-version, software-version) | `system/resource`, `system/routerboard` | |
| `/components/component[name]` for sensors, fans and power supplies | `system/health` | |
| `/interfaces/interface` (name, type, description, enabled, mtu, admin-status, oper-status, counters, last-change, interface-transitions) | `interface`, `interface/ethernet`, `system/clock` | `description`, `enabled`, `mtu` |
| `.../ethernet` (mac-address, auto-negotiate, port-speed, duplex-mode, error counters, aggregate-id) | `interface/ethernet`, `interface/bonding` | |
| `.../aggregation` (lag-type, min-links, member) | `interface/bonding` | |
| `.../ethernet/state` (negotiated-port-speed, negotiated-duplex-mode; absent while the link is down) | `interface/ethernet`, `interface/ethernet/monitor` | |
| `/components/component[name=<port>]` for SFP ports (`type` TRANSCEIVER, part-no, `transceiver/state`: present, vendor, fault-condition; with a DDM-capable module also temperature, supply-voltage, laser-bias-current, output-power, input-power) | `interface/ethernet`, `interface/ethernet/monitor` | |
| `.../ethernet/poe/state` (enabled, power-used) | `interface/ethernet/poe`, `interface/ethernet/poe/monitor` | |
| `/lacp/interfaces/interface[name]/members/member[interface]/state` (interface, synchronization, aggregatable, collecting, distributing, system-id) for 802.3ad bonds | `interface/bonding`, `interface/bonding/monitor` | |
| `/access-points/access-point[hostname]/ssids/ssid[name]/clients/client[mac]` (mac, rssi, rx-phy-rate, tx-phy-rate, connection-time, ipv4-address) | `interface/wifi/registration-table`, `system/identity` | |
| `.../routed-vlan` (vlan, and `parent-interface`, which is not in OpenConfig) | `interface/vlan` | create and delete of VLAN interfaces |
| `.../subinterfaces/subinterface[index=0]/ipv4`, `ipv6` (addresses, neighbors) | `ip/address`, `ipv6/address`, `ip/arp`, `ipv6/neighbor` | address `config/ip` and `config/prefix-length`, create and delete |
| `/lldp/interfaces/interface[name]/neighbors/neighbor[id]` | `ip/neighbor` | |
| `/network-instances/network-instance[name]` (type, description, interfaces). VRFs are `L3VRF`, bridges are `L2VSI` | `ip/vrf`, `interface/bridge`, `interface/bridge/port` | |
| `.../network-instance[name=<bridge>]/vlans/vlan[vlan-id]` (vlan-id, status, members/member[interface]) | `interface/bridge`, `interface/bridge/vlan` | |
| `/interfaces/interface[name]/ethernet/switched-vlan/state`, `.../aggregation/switched-vlan/state` (interface-mode, native-vlan, access-vlan, trunk-vlans) | `interface/bridge/port`, `interface/bridge/vlan`, `interface` | |
| `/stp` (global enabled-protocol, `rstp/state` bridge leaves, `rstp/interfaces/interface[name]/state` per port) | `interface/bridge`, `interface/bridge/port`, `interface/bridge/monitor` | |
| `/mikrotik-monitoring/stp/interface[name]/state` (topology-changes, discard-transitions, seconds-since-topology-change) | `interface/bridge`, `interface/bridge/port`, `interface/bridge/port/monitor` | |
| `.../protocols/protocol[identifier=STATIC][name=STATIC]/static-routes` | `ip/route`, `ipv6/route` | next hops create and delete, `static/config/description` |
| `.../protocols/protocol[identifier=BGP][name=BGP]/bgp` (global as and router-id, neighbour state) | `routing/bgp/connection`, `routing/bgp/session` | |
| `/certificates/certificate[name]/state` (custom tree: name, common-name, subject-alt-names, issuer, not-before, not-after, days-remaining, expired, fingerprint, trusted, private-key, key-type, key-size, ca) | `certificate`, `system/clock` | |
| `/mikrotik-monitoring` (custom tree, state only): `bgp-sessions/session[address]` (messages-sent, messages-received, bytes-sent, bytes-received, uptime), `containers/container[name]` (running, memory-current, cpu-usage, restart-count), `dhcp-servers/server[name]` (leases-total, leases-bound), `conntrack` (entries, max-entries), `poe/port[name]` (status, voltage, current) | `routing/bgp/session`, `container`, `ip/dhcp-server`, `ip/dhcp-server/lease`, `ip/firewall/connection/tracking`, `interface/ethernet/poe/monitor` | |
| `.../afts` (ipv4-unicast, ipv6-unicast, next-hop-groups, next-hops) | `ip/route`, `ipv6/route` | |

A resource the device does not have, such as a package that is not installed, reads as empty. A root Get still answers.

### RPCs

#### gNMI

- **Capabilities**, which needs no credentials.
- **Get**, with any path in the table, a parent container, or `/` for everything. List keys filter (`interface[name=ether1]`), and a missing key or `*` selects every entry. `type` CONFIG or STATE limits the result to `config` or `state` leaves. The agent fetches the REST resources a Get needs in parallel, six at a time.
- **Set**. The agent checks every operation in the request before it writes anything, then applies the deletes, then the replaces and updates, in request order. Writes to the same RouterOS record go out as one call. RouterOS has no transaction across calls, so a failure while writing is not rolled back.
  - **Replace is handled as update.** Leaves the request leaves out are not removed or reset. A replace of a DNS leaf-list does replace the list, because that is the leaf's value.
  - **Create** of a list entry is a Set of its leaves. An address needs `config/ip` and `config/prefix-length`; a VLAN interface needs `config/name`, `config/type`, `routed-vlan/config/vlan` and `routed-vlan/config/parent-interface`; a static next hop needs `config/next-hop` or `interface-ref/config/interface`. The leaves of one entry can come in any order in one request, and an entry is checked as a whole after every update is planned. A request that gives only some of the required leaves of a new entry is refused. Setting an entry to what it already is changes nothing.
  - **Delete** works on a whole DNS host entry and on its `ipv4-address`, `ipv6-address` and `alias` leaf-lists, on an NTP or DNS `server[address]`, on an `address[ip]`, on a VLAN `interface[name]`, on a static `next-hop[index]` and on a whole `static[prefix]`. A delete and a create of the same entry in one request work, because deletes are planned first. Deleting something that does not exist succeeds and changes nothing, as gNMI requires. Any other delete is refused with `InvalidArgument`.
  - Wildcards are not allowed in a Set path, and every list key is required.
  - Changes that could cut the agent off from the device are refused; see [Safety guards](#safety-guards).
- **Subscribe**, in ONCE, POLL and STREAM mode. STREAM supports SAMPLE, TARGET_DEFINED (which samples) and ON_CHANGE. Over REST each sample is a set of REST calls, so `sample_interval` and `heartbeat_interval` must be at least 5 seconds. With the RouterOS API (`ROUTEROS_API_PORT`), every menu a SAMPLE subscription reads is kept as a live table by `<menu>/print =interval=1s` on one api-ssl session per stream; samples read those tables instead of REST, and `sample_interval` may go down to 1 second if every menu has one. The default `sample_interval` is 10 seconds.
  - **ON_CHANGE is pushed where RouterOS can push.** With the RouterOS API (`ROUTEROS_API_PORT`, api-ssl), each menu an ON_CHANGE path reads runs `<menu>/listen`, and a change samples the subscription right away (about 0.2 s on a CHR). Menus without listen (singletons such as `system/identity`) are printed every second instead (`<menu>/print =interval=1s`) and a differing print counts as a change. Counters change without a listen event, so they are only seen by the fallback below. Without the API, or as that fallback, the agent samples the subscribed paths every `GNMI_ONCHANGE_INTERVAL` (default 10 seconds) and compares each leaf with the last value it sent. It sends all current values first, then `sync_response`, then only leaves whose value changed, and a `delete` for each path that was present and is gone. A change that reverts between two samples is not seen. Counters and uptime-like leaves change on every sample, so subscribe to state leaves such as `oper-status` rather than `counters`. `sample_interval` is ignored for ON_CHANGE. ON_CHANGE in a ONCE or POLL subscription is refused with `InvalidArgument`.
  - **A keyed path that matches nothing is an empty set** in an ON_CHANGE or `suppress_redundant` subscription. The stream stays open, and the entry is sent as an update when it appears. A SAMPLE subscription without `suppress_redundant` ends the stream with `NotFound`.
  - **`suppress_redundant`** makes a SAMPLE or TARGET_DEFINED subscription behave the same way: unchanged leaves are not resent.
  - **`heartbeat_interval`**, when set, resends every current value of that subscription at that period even if nothing changed.
  - **`updates_only`** skips the initial values. The agent still takes a first sample so that later changes are detected.
  - An error while sampling ends the stream.

Encodings: JSON_IETF, JSON and PROTO. JSON_IETF follows RFC 7951: 64-bit integers and decimal64 values are strings, and identities carry their module (`"iana-if-type:ethernetCsmacd"`). PROTO sends decimal64 and ieeefloat32 values as `double_val` and leaf-lists as `leaflist_val`.

To set a leaf-list with gnmic, use `--update 'path:::json:::["a","b"]'`. gnmic's `--update-value` flag splits its argument on commas and drops the brackets.

#### gNOI System

gNOI requests carry no target, so the device goes in the gRPC metadata key `target`, next to `username` and `password`. The same domain, allow list and credential rules apply as for gNMI. gnoic cannot set extra metadata; [grpcurl](https://github.com/fullstorydev/grpcurl) can:

```sh
grpcurl -import-path <dir with github.com/openconfig/gnoi> -proto github.com/openconfig/gnoi/system/system.proto \
    -H 'username: alice' -H 'password: <password>' -H 'target: switch1' \
    -d '{"destination":"192.0.2.1","count":3}' gnmi.example.com:9339 gnoi.system.System/Ping
```

| RPC | RouterOS | Notes |
|---|---|---|
| Ping | `/ping` | Needs the `test` policy. RouterOS answers when every packet is done, so the replies arrive together, followed by the summary. Default 5 packets, at most 100. Continuous ping (`count -1`) and intervals under 10 ms are refused. `size` excludes headers, as in gNOI; the agent adds 28 (IPv4) or 48 (IPv6) for RouterOS. `wait` is ignored. |
| Traceroute | `/tool/traceroute` | Needs the `test` policy. One probe per hop, ICMP or UDP. Hops that do not answer have state `NONE`. TCP probes, `initial_ttl` above 1 and `do_not_fragment` are refused. |
| Time | `/system/clock` | The device's clock. |
| Reboot | `/system/reboot` | Needs the `reboot` policy. Only an immediate `COLD` reboot of the whole device. A delay, another method, or a subcomponent is refused. If the device drops the connection before it answers, the agent returns `Unknown`, because it cannot tell whether the reboot started. |

Every other System RPC returns `Unimplemented`.

#### How values are mapped

- RouterOS has no subinterfaces in the OpenConfig sense. Every address and neighbour is reported on `subinterface[index=0]` of the interface it is configured on, including VLAN interfaces.
- `type` maps the RouterOS interface type to an `iana-if-type` identity (`ether` is `ethernetCsmacd`, `vlan` is `l2vlan`, `wifi` and `cap` are `ieee80211`, `bond` is `ieee8023adLag`). Unknown types are `other`; see [Interface types](#interface-types).
- `oper-status` is `UP` when the interface is running and not disabled. `admin-status` follows `disabled`.
- `config/mtu` is the configured MTU. `state/mtu` is `actual-mtu`.
- The counters in `interface` leave out a counter that is zero, and those read as 0. The counters in `interface/ethernet` depend on the switch chip, so an ethernet counter appears only when the port reports it. `in-unicast-pkts` is `rx-unicast` where the chip has it, otherwise received packets minus broadcast and multicast.
- `ethernet` `port-speed` and `duplex-mode` are the configured values, which RouterOS has only when auto-negotiation is off. With auto-negotiation on, only `auto-negotiate` is reported. Negotiated speed is not reported.
- A VLAN interface reports its VLAN ID in `routed-vlan`, and its parent in `routed-vlan/config|state/parent-interface`, a leaf that is not in the OpenConfig YANG.
- `aggregation` `lag-type` is `LACP` for `802.3ad` and `STATIC` for every other bonding mode. Each member port reports its bond in `ethernet/state/aggregate-id`.
- `boot-time` and BGP `last-established` are the agent's clock minus the device's uptime, rounded to a second.
- Mount point sizes are in megabytes of 10^6 bytes, as `openconfig-system` defines them.
- NTP `stratum` and `offset` appear only on the server the clock is synchronised to. RouterOS reports the offset in milliseconds; OpenConfig wants nanoseconds.
- Remote logging servers are the `remote` actions that at least one enabled logging rule uses.
- Health sensors become components. A `*-temperature` sensor is a `SENSOR` with `temperature/instant`. `fanN-speed` is a `FAN` with `fan/state/speed`. `psuN-state` is a `POWER_SUPPLY` whose `oper-status` is `ACTIVE` when RouterOS says `ok` and `INACTIVE` otherwise. `psuN-voltage` and `psuN-current` become that supply's `output-voltage` and `output-current`, and a board `voltage` sensor becomes `input-voltage` of a `POWER_SUPPLY` named `power-input`. None of the tested devices report these voltages, so those three mappings are untested. PoE readings and `fan-state` have no OpenConfig leaf.
- `/lldp` lists every neighbour in `ip/neighbor`, whether MNDP, LLDP or CDP found it. OpenConfig has only an LLDP model. The neighbour `id` is its MAC address. `system-description` is the neighbour's own description, or its platform, board and version.
- The RouterOS VRF `main` is the network instance `default`. Other VRFs are `L3VRF` instances.
- Protocols are named `protocol[identifier=STATIC][name=STATIC]` and `protocol[identifier=BGP][name=BGP]`, and appear only where they are used.
- A static route's next-hop `index` is the index in its comment marker (see [Static route writes](#static-route-writes)), otherwise its RouterOS id without `*`. A blackhole route has next hop `DROP`, and a route through an interface has `LOCAL_LINK` with the interface in `interface-ref`. `preference` is the RouterOS distance.
- BGP neighbours come from sessions, joined to their connection for description and VRF. A connection with one remote address and no session is `IDLE`. A connection with a remote address range is a listener, not a neighbour. `prefixes/received` is RouterOS `prefix-count`, reported under the session's address family (see [BGP address families](#bgp-address-families)).
- The forwarding table (`afts`) is simplified. Each active route has a next-hop group whose id is the route's RouterOS id, with one next hop per gateway. Inactive routes are left out. `origin-protocol` is set for BGP, static, connected, OSPF and RIP routes, and left out for others such as DHCP.
- Static DNS: a host entry collects the enabled A and AAAA records of a name, and CNAME records pointing at it as aliases. Setting a leaf-list makes the records match it: missing records are added, extra ones removed. Disabled records, dynamic records, regexp records and other types are not read or changed.

- Addresses RouterOS assigned itself (`dynamic`, for example from DHCP) are reported under `state` only. They have no `config/ip` or `config/prefix-length`, because they are not configuration.

#### Safety guards

The agent manages the device over the network, so some changes would cut it off. The model asks the device client for the protected addresses once per Set, and only when a guarded change is planned:

- the addresses the target name resolves to, and
- the address the device sees the agent at. The agent finds it with a UDP "dial" to the target that sends no packet. It is a best effort and is left out when the system cannot tell.

If the lookup fails, the guarded change is refused. The guards are checked while planning, so a refused Set changes nothing.

- An address create, prefix-length change or delete is refused when the address is a protected address, or when its subnet (old or new prefix length) contains one. The connected route of that subnet can be the way the device and the agent reach each other, even when the target name resolves to an address on another interface.
- A VLAN interface delete is refused when any address on it is refused by the rule above.
- A static route create or delete in the `main` table is refused when its prefix contains a protected address. A default route always contains it, so default routes in `main` cannot be changed through the agent. This is conservative. Routes in other VRFs are not checked, because the agent's traffic does not use them.

NTP and DNS server lists have no guard: the agent uses neither the device's resolver nor its clock.

Dynamic addresses cannot be changed or deleted. Only VLAN interfaces can be deleted; deleting any other type is refused.

#### Server lists

`/system/ntp/servers/server[address]` and `/system/dns/servers/server[address]` edit the comma list `servers` of `system/ntp/client` and `ip/dns`. Setting `config/address` adds the address at the end if it is not already there. Deleting the entry removes it, and deleting one that is not there succeeds. Several edits in one request go out as one `set` call. NTP accepts an IP address or a host name; DNS accepts only IP addresses. A DNS server in `dynamic-servers` (learned, for example, from DHCP) is listed but cannot be deleted. `dynamic-servers` is never written.

#### Address and VLAN interface writes

Addresses are only on `subinterface[index=0]`, and the interface must exist. A new address needs both `config/ip` and `config/prefix-length`. Setting a different `prefix-length` on an existing static address changes it in place.

A RouterOS VLAN interface is a top-level `interface` of type `l2vlan`, with its VLAN ID and parent under `routed-vlan`. This keeps one RouterOS object at one path; the OpenConfig shape of a tagged subinterface on the parent would need an invented name and would show the same object twice. A new VLAN interface needs all four leaves (`config/name`, `config/type` set to `l2vlan`, `routed-vlan/config/vlan` from 1 to 4094, `routed-vlan/config/parent-interface` naming an existing interface). An existing VLAN interface keeps its VLAN ID and parent: setting other values is refused, so delete it and create it again. `description`, `enabled` and `mtu` of a new VLAN interface are set in a later request. Addresses on a VLAN interface created in the same request are allowed.

#### Static route writes

RouterOS numbers routes itself, and OpenConfig keys a next hop by an index the client chooses. The agent stores the index in the route's comment as a leading marker, `[nh=<index>]`, followed by the description if there is one. The comment is the only free-form field on a route, and it survives export and backup. On read, a comment that starts with the marker gives the index and the rest is the description; any other comment is the description and the index is the RouterOS id without `*`. A marker anywhere else in a comment is not read.

- The index is 1 to 32 letters, digits, `-` or `_`, and must be unique among the static routes of the same prefix and table, including the ids of unmarked routes.
- `config/next-hop` is an address of the prefix's family or `DROP` (a blackhole). `interface-ref/config/interface` adds `%<interface>` to the gateway, or is the whole gateway when there is no address. `config/preference` is the distance, 1 to 255.
- The network instance `default` is the `main` table; any other name must be an existing VRF and is written as `routing-table`.
- An existing next hop is never changed. The same values change nothing; other values are refused with a message to delete it and create it again.
- `static[prefix]/config/description` sets the description of every static route of the prefix and keeps each marker. A description cannot start with `[nh=` on an unmarked route.
- Deleting `next-hop[index]` removes that route. Deleting `static[prefix]` removes every static route of that prefix in the table.
- Only static routes that are not dynamic are read or changed.

#### Link flaps

- `state/last-change` is the later of RouterOS `last-link-up-time` and `last-link-down-time`, in nanoseconds since the Unix epoch. RouterOS prints these in the device's local time, so the agent applies `gmt-offset` from `system/clock`. The leaf is left out when the interface has neither time or the device has no clock row.
- `state/counters/interface-transitions` counts changes to or from UP, so a flap from UP to DOWN and back counts 2 (this is the `openconfig-interfaces` definition). RouterOS has only `link-downs`, which counts the DOWN half. The agent reports `2 * link-downs`, plus 1 while the interface is running and not disabled. Every down follows an up, and the up still in effect has no down yet. This is derived, not read from the device, and it assumes the first up after boot counts as a change. The counter resets at reboot, as RouterOS does. `carrier-transitions` and `link-transitions` are not provided.

#### Interface types

Mapped, beyond the types in the list above: `veth`, `vrrp` and `vxlan` are `propVirtual`, `lte` is `wwanPP`, `ovpn`, `l2tp`, `sstp` and `pptp` (`-in` and `-out`) are `ppp`, and `gre`, `gre6`, `ipip`, `eoip` and `wireguard` are `tunnel`. These types stay `other` because `iana-if-type` has no clearly fitting identity or they are untested: every RouterOS type not named in this section, for example `vpls`, `6to4`, `mesh`, `pwr-line`, `traffic-gen`. On the tested devices (a router, a switch with bonds, an access point) every interface has a mapped type and none reads `other`.

#### BGP address families

A session's address family is what both ends announce (`local.afi` and `remote.afi`). If exactly `ip` is common, the neighbour has an `IPV4_UNICAST` entry. If exactly `ipv6` is common, it has `IPV6_UNICAST`. In every other case the neighbour has no `afi-safi` entry and no `prefixes/received`: both families on one session, `vpnv4`, `l2vpn`, and a session that announces nothing. RouterOS has one `prefix-count` per session, so it cannot be split per family, and a wrong family is worse than none. An idle neighbour (configured, no session) has none either.

#### Certificate inventory

`/certificates` is not an OpenConfig model, because OpenConfig has no certificate inventory, and gNSI certz is for rotation, not listing. It is a small custom tree with one list, `certificate[name]`, and `state` leaves only. `Capabilities` lists it as `mikrotik-certificate-inventory`, organization `mikrotik-gNMI`, so a client can tell it apart.

- `not-before` and `not-after` are nanoseconds since the epoch. RouterOS prints them without a zone, and the agent reads them in the device's `gmt-offset`. This could not be told apart from UTC on the tested devices, which were at offset 0 when checked, so a device with another offset is the case to watch. Both are left out when the device has no clock row.
- `days-remaining` is the whole days from the agent's clock to `not-after`, rounded down, so it is negative once expired. `expired` is derived from `not-after` the same way, and falls back to the RouterOS `expired` flag when there is no date.
- `private-key` says only whether the device holds a private key for the certificate. Key material is never read or returned.
- `ca` is true when RouterOS sets `authority`, or when the key usage has `key-cert-sign`. RouterOS leaves `authority` false on imported intermediate certificates.
- `key-size` is a string, because RouterOS gives a curve name such as `secp384r1` for EC keys. `subject-alt-names` keeps RouterOS's `DNS:` and `IP:` prefixes.

#### Monitoring leaves
`/mikrotik-monitoring` is a custom tree like `/certificates`, with state leaves only. `Capabilities` lists it as `mikrotik-monitoring`, organization `mikrotik-gNMI`. OpenConfig has no leaf for these values.
- Negotiated speed, transceiver, PoE, LACP and Wi-Fi client leaves come from the `monitor` commands and the registration table, which RouterOS only answers per record. One request costs one extra REST call for each of these resources, and the monitor answers are cached for `GNMI_MONITOR_TTL`.
- Transceiver components are named after the port and exist only on ports with an SFP cage. The DDM leaves (temperature, supply-voltage, laser-bias-current, output-power, input-power) appear only when the module reports diagnostics. They are mapped from the RouterOS field names `sfp-temperature`, `sfp-supply-voltage`, `sfp-tx-bias-current`, `sfp-tx-power` and `sfp-rx-power` and are not verified on hardware: the modules tested are passive copper cables. Serial numbers and the module EEPROM are never read.
- `bgp-sessions` has one entry per BGP session address. `uptime` is nanoseconds and is left out for a session that is not established.
- `containers` reads four fields of each container. Environment variables, mounts, commands and keys are never read or returned.
- `dhcp-servers` counts the leases of each server. Pool usage is not exposed.
- `conntrack` is the connection tracking table size and limit.
- `stp/interface[name]/state` has the topology-change counters of each port of an enabled RSTP bridge, with the same names as `/stp/rstp/interfaces/interface`. See [Spanning tree](#spanning-tree).
- Removed leaves: `components/component/transceiver/state/vendor-rev` (the SFP module revision string) is no longer served. A module revision is not a measurement and gnmic exported it only when it read as a number. Clients that read it get no leaf, and the `sfp-vendor-revision` field of the ethernet monitor is no longer requested.
- `poe/port` has the PoE status, voltage in volts and current in amperes. The voltage and current are absent while the port has no load. REST gives the current in milliamperes and the agent converts it.
- Wi-Fi client `hostname` is the identity of the device that was asked. On a CAPsMAN manager, the table covers every managed access point, so the client is listed under the manager. Per-client byte counters are not exposed, because the direction order of RouterOS's `bytes` field is not documented. `rx-phy-rate` and `tx-phy-rate` are whole Mbps, rounded down. `rssi` is an `int8`, but JSON_IETF sends it as a string, like every `int64` leaf.
- LACP `synchronization` is `IN_SYNC` for a member in the bond's active ports and `OUT_SYNC` otherwise. `aggregatable`, `collecting` and `distributing` follow it. The partner id and key are not exposed.

#### Bridge VLANs
Read-only. Each RouterOS bridge is a network instance of type `L2VSI`, named after the bridge. A bridge named `default`, or named like a VRF, is left out so the VRF or the default instance keeps the name.
- A bridge with `vlan-filtering=no` is listed with its ports under `interfaces/interface`, but has no `vlans` list and its ports have no `switched-vlan` leaves, because RouterOS ignores VLAN tags there. The default instance has no VLAN table.
- On a filtering bridge, `vlans/vlan[vlan-id]` has one entry per id in the `vlan-ids` of the enabled `interface/bridge/vlan` rows (`20-25,30` is expanded to single ids; ids outside 1 to 4094 are dropped). `state/status` is always `ACTIVE`. `members/member[interface]` lists every port named in `tagged`, `untagged`, `current-tagged` or `current-untagged`, including dynamic (MVRP) membership and the bridge itself when it is named. A disabled VLAN row is ignored.
- The YANG list `members/member` has no key. A gNMI path needs one to tell entries apart, so the agent adds `interface` as a key: `member[interface=ether2]/state/interface`. The YANG shows `member/state/interface`, without the `interface-ref` container some other implementations use.
- `switched-vlan/state` is listed for Ethernet ports (`ethernet/`) and bonds (`aggregation/`) that belong to a filtering bridge. Other port types (wifi, veth) have no such container in OpenConfig and are not listed. A port is in TRUNK mode when it is tagged in at least one VLAN or has `frame-types=admit-only-vlan-tagged`, otherwise ACCESS. TRUNK: `trunk-vlans` holds the tagged ids as `N` or `N..M` strings (the YANG type is a union of an id and a range, and the agent always sends strings), and `native-vlan` is the `pvid` when the port is untagged in that VLAN or its `frame-types` admit untagged frames. ACCESS: `access-vlan` is the `pvid`.
#### Spanning tree
Read-only, from RouterOS RSTP. OpenConfig has one tree for the device, so it is a summary of all bridges.
- `/stp/global/state/enabled-protocol` has `RSTP` if an enabled bridge has `protocol-mode=rstp`, and `MSTP` for `mstp`. Disabled bridges are ignored. Legacy `stp` and `none` are not listed.
- `/stp/rstp/interfaces/interface[name]/state` has one entry per port of an enabled RSTP bridge (the name is the interface, which is unique across bridges): `name`, `cost` (the in-use `actual-path-cost`), `port-priority`, `port-num`, `role`, `port-state`, `designated-cost`, `designated-bridge-priority` and `-address`, `designated-port-priority` and `-num`, `forward-transisitions` (spelled as in the YANG), and `counters/bpdu-sent` and `bpdu-received`. Ports of `mstp` and `none` bridges are not listed. `role` is ROOT, DESIGNATED, ALTERNATE or BACKUP and is left out for a port that has no role (disabled or inactive). `port-state` is DISABLED for a disabled or inactive port, otherwise FORWARDING, LEARNING or BLOCKING from the `forwarding` and `learning` flags. The YANG has no `edge-port`, `link-type` or per-port topology-change leaves, so those are not in this tree. The topology-change counters are under `/mikrotik-monitoring/stp`, below.
- `/stp/rstp/state` (`bridge-priority`, `max-age`, `forwarding-delay`, `hold-count`, `bridge-address`, `designated-root-priority`, `designated-root-address`, `root-port`, `root-cost`) is listed **only when exactly one enabled bridge runs RSTP**. With several, any one value would be a guess, so all of them are left out. Devices with extra bridges for containers or loopbacks therefore show only the per-port data. `hello-time` and `hold-time` are not provided: RouterOS has no hello-time setting. The bridge-level `topology-changes` and `last-topology-change` are not provided either: RouterOS keeps those counters per port, so they are under `/mikrotik-monitoring/stp`.
- The port list of RouterOS already carries the monitor state, so port role and state are read live. Only the bridge-level root data needs `interface/bridge/monitor`. The monitor is a POST that costs the device more than a read, so the agent keeps its answer for `GNMI_MONITOR_TTL` (default 30 seconds) per device and caller. The caller's user name and a hash of the password are part of the key, so one user's answer never goes to another, and identical requests at the same moment share one call. With this, `/stp/rstp/state` can lag the device by up to 30 seconds. Set `GNMI_MONITOR_TTL=0` to turn the cache off.
- `/mikrotik-monitoring/stp/interface[name]/state` has one entry per port of an enabled RSTP bridge, the same set as `/stp/rstp/interfaces/interface`, and reads the port `monitor` of RouterOS:
  - `topology-changes` is the `topology-changes` counter of the port. It climbs on every topology change the port sees.
  - `discard-transitions` is the `discard-transitions` counter of the port.
  - `seconds-since-topology-change` is the `last-topology-change` field, converted from a duration to whole seconds. It is left out for a port that has never seen a change. Between two samples it grows by the sample interval, so a value that falls is a new topology change.
  - One `POST` of the port `monitor` with the numbers of all RSTP ports answers every port, so a device with 28 ports costs one extra REST call per cache lifetime, not 28. The answer is cached for `GNMI_MONITOR_TTL`.
  - The leaves are `Uint64` counters and a gauge. A storm shows as a steady rise of `topology-changes` on the ports that receive the changes, with `seconds-since-topology-change` of a few seconds.
To expose another leaf, add it in `internal/model`. Each leaf names its table, how its list keys come from a row, how its value is read, and for a writable leaf how a new value turns into RouterOS changes.

### How a request is handled

1. The client sends the device name in the request prefix (`Prefix.Target`), for example `switch1`.
2. The agent appends `TARGET_DOMAIN`, giving `switch1.example.com`, and resolves it.
3. Every address the name resolves to must be inside `ALLOW_CIDRS`. Otherwise the agent refuses with `PermissionDenied`. It connects to the address it checked, so a DNS change between the check and the connection has no effect.
4. The agent calls `https://switch1.example.com/rest/...` and verifies the device's certificate against that name.
5. The client's gNMI `username` and `password` metadata become the HTTP Basic credentials on that call. The agent keeps no accounts and no secrets. RouterOS decides what the user may do.

A target is a single host name: letters, digits and hyphens. A name with a dot, slash, colon or `@` is refused, so a client cannot point the agent outside `TARGET_DOMAIN`. Redirects are never followed.

| Situation | gRPC code |
|---|---|
| No `username` metadata | `Unauthenticated` |
| Device answers 401 | `Unauthenticated` |
| Device answers 403, or 500 `not allowed` or `not enough permissions` | `PermissionDenied` |
| Name resolves outside `ALLOW_CIDRS` | `PermissionDenied` |
| Missing or malformed target | `InvalidArgument` |
| Name does not resolve | `NotFound` |
| Device unreachable or certificate not valid | `Unavailable` |

Capabilities needs no credentials, because it does not contact a device.

### Environment variables

All settings are environment variables.

| Variable | Required | Meaning |
|---|---|---|
| `TARGET_DOMAIN` | yes | Appended to the target, for example `example.com`. |
| `ALLOW_CIDRS` | yes | Comma-separated networks the target must resolve into, for example `10.0.10.0/24`. |
| `TARGET_PORT` | no | REST port. Default `443`. |
| `ROUTEROS_CA_FILE` | no | PEM file with extra CA certificates for device certificates, for example a staging CA. The system roots stay trusted. |
| `ROUTEROS_API_PORT` | no | api-ssl port of the devices, for `listen` and live tables (see Subscribe). Default `8729`. `off` keeps every subscription on REST. The user needs the `api` policy, which REST needs anyway. If the API cannot be reached, the stream falls back to REST. |
| `GNMI_LISTEN` | no | Listen address. Default `:9339`. |
| `GNMI_ONCHANGE_INTERVAL` | no | How often an ON_CHANGE subscription samples the device, as a Go duration such as `30s`. Default `10s`. A value below `5s` stops the agent at start. |
| `GNMI_MONITOR_TTL` | no | How long the answer of a RouterOS `monitor` command (bridge root data under `/stp/rstp/state`, and the negotiated speed, transceiver, PoE and LACP leaves) is reused for the same device and caller. Default `30s`. `0` turns the cache off. |
| `METRICS_LISTEN` | no | Address for the Prometheus endpoint, for example `:9340`. Default empty: no listener. See [Agent metrics](#agent-metrics). |
| `TLS_CERT`, `TLS_KEY` | no | PEM files for the gNMI server, or patterns with `*` such as `/le/fullchain*.pem`. Defaults `/certs/tls.crt` and `/certs/tls.key`. |
| `TLS_RELOAD_SECONDS` | no | How often to look for a newer certificate. Default `60`. |

### Audit log

The agent writes one line to standard output for every gNMI and gNOI call when it finishes, in `log/slog` text form:

```
time=... level=INFO msg=request user=alice peer=203.0.113.5:51234 target=switch1 rpc=/gnmi.gNMI/Set ops=update:/system/config/hostname code=OK duration=41ms rest_calls=3 rest_ms=57
```

- `user` is the `username` metadata, empty when absent. `target` is `Prefix.Target` for gNMI and the `target` metadata for gNOI. `rpc` is the full method name. `code` is the gRPC status code name.
- `ops` lists the operations with their paths: `get:<path>`, `delete:<path>`, `replace:<path>`, `update:<path>`, and `subscribe:<mode>:<path>` (for STREAM, `<mode>` is `STREAM/<subscription mode>`). gNOI calls log no `ops`.
- `rest_calls` is the number of REST requests the call sent to the device and `rest_ms` is the summed time of those requests in milliseconds. Requests run in parallel, so `rest_ms` can exceed `duration`. `rest_ms` is the time of the HTTP exchange and excludes the wait for a slot in the device's queue. A cached `monitor` answer sends no request.
- A Subscribe also logs a `msg=start` line when its first message arrives, because a stream can last for days. The `msg=request` line follows when it ends, and its `rest_calls` and `rest_ms` total the whole stream.
- The log never contains the password, an `Update` value or a gNOI argument. Paths and other client-supplied text are quoted by slog, so a client cannot add lines.
- Failed attempts are logged too, including calls with missing credentials. A call that is refused by the allow list or rejected by the device shows its `code`.
- The log goes to standard output only. Collect it with the container's log driver or the RouterOS container `logging=yes`.

### Agent metrics

With `METRICS_LISTEN` set, the agent serves Prometheus metrics at `/metrics` on that address. The default is off and no listener starts. The endpoint is plain HTTP without authentication and serves nothing else, so firewall it to the monitoring host.

| Metric | Type | Labels |
|---|---|---|
| `mikrotik_gnmi_rest_requests_total` | counter | `target`, `resource`, `method` |
| `mikrotik_gnmi_rest_errors_total` | counter | `target`, `error_class` |
| `mikrotik_gnmi_rest_request_duration_seconds` | histogram, buckets 0.01 0.025 0.05 0.1 0.25 0.5 1 2.5 5 10 | `target` |
| `mikrotik_gnmi_rest_in_flight` | gauge | `target` |
| `mikrotik_gnmi_rest_gate_waits_total` | counter | `target` |
| `mikrotik_gnmi_rest_gate_wait_seconds_total` | counter | `target` |
| `mikrotik_gnmi_rpc_requests_total` | counter | `target`, `rpc`, `code` |
| `mikrotik_gnmi_subscriptions_active` | gauge | `target`, `mode` |

The agent also exports the standard `go_` and `process_` metrics. A histogram is exposed as three kinds of series: `mikrotik_gnmi_rest_request_duration_seconds_bucket` (with `le`), `_sum` and `_count`. Query the 95th percentile with `histogram_quantile(0.95, sum by (le) (rate(mikrotik_gnmi_rest_request_duration_seconds_bucket[5m])))`. The mean is `rate(..._sum) / rate(..._count)`.

Typical queries:

| Question | Query |
|---|---|
| REST calls per second sent to each device | `sum by (target) (rate(mikrotik_gnmi_rest_requests_total[5m]))` |
| REST failures by class | `sum by (target, error_class) (rate(mikrotik_gnmi_rest_errors_total[5m]))` |
| Mean wait for a REST slot | `rate(mikrotik_gnmi_rest_gate_wait_seconds_total[5m]) / rate(mikrotik_gnmi_rest_gate_waits_total[5m])` |
| Streams refused with `NotFound` | `sum by (target) (rate(mikrotik_gnmi_rpc_requests_total{code="NotFound",rpc="/gnmi.gNMI/Subscribe"}[5m]))` |
| Open Subscribe streams | `sum by (target) (mikrotik_gnmi_subscriptions_active{mode="STREAM"})` |

- `rest_requests_total` counts every REST request sent to a device, which is the load the device sees. A call that leaves the queue before it gets a slot sends nothing and is not counted. Its gRPC code shows in `rpc_requests_total`.
- `rest_errors_total` counts failed requests. `error_class` is `3xx`, `4xx`, `5xx` (the HTTP status class), `timeout`, `canceled`, `connection` or `decode` (the answer was not valid JSON).
- `rest_request_duration_seconds` measures the HTTP exchange and excludes the wait for a slot. `rest_in_flight` counts the requests that hold a slot, so it never exceeds 2 per target.
- `rest_gate_waits_total` counts the REST requests that found both slots of the device taken and had to queue. A request that gets a slot at once does not count, and a queued request counts once even if its deadline ends before it gets a slot. `rest_gate_wait_seconds_total` adds the seconds those requests spent queued, up to the moment they got a slot or gave up. `rate(rest_gate_wait_seconds_total) / rate(rest_gate_waits_total)` is the mean wait.
- `rpc` is the full gRPC method name and `code` the gRPC status code name. `mode` is the Subscribe list mode: `ONCE`, `POLL` or `STREAM`.
- `resource` is the REST path without its query and without record ids (`*1F` segments), so it names a table, not a record.
- `target` is the device name from the request. The first 256 distinct names keep their name and later ones are `other`. A request without a target is `none`. User names, passwords and device addresses are never labels.

### Layout

| Path | Purpose |
|---|---|
| `cmd/gnmi-agent` | `main`: reads env, loads the TLS key pair, starts the server. |
| `internal/audit` | gRPC interceptors that write the audit log. |
| `internal/gnmisrv` | gNMI service, Subscribe, credential pass-through, error mapping. |
| `internal/model` | The OpenConfig to RouterOS mapping, path matching, value conversion and Set planning. |
| `internal/gnoisrv` | gNOI System: Ping, Traceroute, Time and Reboot. |
| `internal/metrics` | The Prometheus registry and the agent's metrics. |
| `internal/routeros` | Target resolution, allow list, and the REST client. |
| `internal/tlsreload` | Serves the newest certificate pair and reloads it without a restart. |
| `examples/gnmic` | Sample gnmic configuration that exports the leaves to Prometheus. |
| `rsc/` | Example RouterOS deploy script. |

## Rules

- Give each person their own RouterOS user. The agent passes the caller's credentials through and holds no credentials of its own.
- Keep the gNMI port, `METRICS_LISTEN` and gnmic's api-server (`:7890`) reachable only from management and monitoring hosts. The metrics endpoints have no authentication.
- Select a device in Prometheus with the `target` label, not `instance`.
- Keep this repository free of real addresses, domains, device names, credentials and keys. Use placeholders such as `example.com` and `10.0.10.0/24`.

## Procedures

### Build and test

```sh
go test ./...
./build.sh          # writes gnmi-arm64.tar and gnmi-arm32.tar (needs Docker Buildx and skopeo)
./build.sh arm32    # one architecture only
```

The image is `FROM scratch` with one static binary and a CA bundle, so the agent can verify device certificates. A scratch image has no trust store of its own. `arm64` is for the router and switches. `arm32` is `linux/arm/v5` (`GOARM=5`, soft-float) for the hAPs. Both are pure Go with `CGO_ENABLED=0`. The binary is about 12 MB.

### Configure TLS

The agent needs one certificate and private key to serve gNMI. Devices need none for the agent, because it only verifies their public certificates. The key must be an unencrypted PEM file. There is no plaintext mode, because gNMI sends the password in request metadata.

#### Automatic renewal with certbot-multidevice

If the router's certificate comes from [mikrotik-certbot-multidevice](https://github.com/n4tash4/mikrotik-certbot-multidevice), the agent can read certbot's own files and follow renewals with no extra step. certbot never overwrites a certificate. It writes `fullchainN.pem` and `privkeyN.pem` with a higher `N` into `archive/<name>/`.

1. Mount that one lineage directory read-only into the agent container. Mount only this directory, not all of `/etc/letsencrypt`, which holds the keys of every device.
2. Set `TLS_CERT=/le/fullchain*.pem` and `TLS_KEY=/le/privkey*.pem`.

The agent serves the pair with the highest number that has both files. It looks for a newer pair every `TLS_RELOAD_SECONDS` (default 60), on the next new connection. If the newer files fail to load, it logs the error and keeps serving the current certificate. `fullchainN.pem` already holds the whole chain, which clients need.

The first renewal happens about 30 days before expiry. The container log shows `tls: serving ... valid until ...` at start and after each reload.

#### Fixed files

A pattern without `*`, `?` or `[` names one file. The agent reloads it when its modification time changes, so replacing the files in place also works. The files must contain the full chain, leaf first. Let's Encrypt's current hierarchy needs two intermediates (`YE1`, then the cross-signed `Root YE`) so that clients holding only an ISRG root can verify it. If clients report `unable to get local issuer certificate`, the chain is incomplete.

RouterOS exports a private key only when you give a passphrase, and then encrypts it, so this route needs `openssl pkey -in x.key -passin pass:<passphrase> -out tls.key` on a workstation. Delete the encrypted export and the decrypted key afterwards. Prefer the certbot route above.

### Monitor with Prometheus

Prometheus does not speak gNMI. [gnmic](https://gnmic.openconfig.net) subscribes to the agent and serves the values on `/metrics`. The sample `examples/gnmic/gnmic.yaml` does this for counters, link state, health, BGP, DHCP, Wi-Fi clients, containers and certificates. The figures below were measured with gnmic 0.50.0 (commit `674204e7`) against a router, a PoE switch, a small access point and a 2.5G switch on RouterOS 7.25.
```sh
docker run --rm -p 9804:9804 -v "$PWD/examples/gnmic:/c" -v "$PWD/ca.pem:/etc/gnmic/ca.pem" \
    -e GNMIC_USERNAME -e GNMIC_PASSWORD ghcr.io/openconfig/gnmic:latest --config /c/gnmic.yaml subscribe
```
Edit the sample first: `targets` holds one entry per device. The key is the device name that the agent receives as `Prefix.Target` (`set-target: true`), and `address` is the agent. `GNMIC_USERNAME` and `GNMIC_PASSWORD` are RouterOS credentials with read access, and `ca.pem` must verify the agent's certificate. A test in `internal/model` fails if a path in the sample is not a registered leaf.
#### Scrape configuration
Prometheus needs one job for each endpoint. The agent, gnmic's Prometheus output and gnmic's api-server are separate targets. Use `target`, not `instance`, to select a device: `instance` on a `gnmi_` series is the gnmic address.
```yaml
scrape_configs:
  - job_name: gnmic            # device series, gnmi_*
    scrape_interval: 30s
    static_configs:
      - targets: ["gnmic.example.com:9804"]
  - job_name: gnmic-api        # gnmic_*, grpc_client_*
    scrape_interval: 30s
    static_configs:
      - targets: ["gnmic.example.com:7890"]
  - job_name: gnmi-agent       # mikrotik_gnmi_*
    scrape_interval: 30s
    static_configs:
      - targets: ["agent.example.com:9340"]   # METRICS_LISTEN
```
Each job also gets `up` and the `scrape_*` series from Prometheus. `up{job="gnmi-agent"}` is 0 when the agent is down, and `gnmic_target_up` is 0 for a device gnmic cannot reach through the agent.
#### gnmic's own metrics
The sample enables gnmic's `api-server` on `:7890` with `enable-metrics: true`. `/metrics` on that port serves gnmic's own `gnmic_` series (subscription and target state, message counts, output writes). The Prometheus output stays on `:9804` and still carries the device data, so Prometheus scrapes both ports. The api-server also serves a control API that adds and removes targets, and it has no authentication by default. Reach `:7890` only from the monitoring host.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `gnmic_target_up` | gauge | `name` | 1 when the gNMI connection to the target is established, otherwise 0. |
| `gnmic_target_connection_state` | gauge | `name` | gRPC connection state: 0 unknown, 1 idle, 2 connecting, 3 ready, 4 transient failure, 5 shutdown. |
| `gnmic_subscribe_number_of_received_subscribe_response_messages_total` | counter | `source`, `subscription` | Subscribe responses received. |
| `gnmic_subscribe_number_of_failed_subscribe_request_messages_total` | counter | `source`, `subscription` | Subscribe requests that failed. |
| `grpc_client_started_total`, `grpc_client_handled_total`, `grpc_client_msg_received_total`, `grpc_client_msg_sent_total` | counter | `grpc_service`, `grpc_method`, `grpc_type`; `handled` also has `grpc_code` | gRPC client counters for gnmic's Subscribe streams. They have no device label. |

`name` and `source` hold the device name, the same value as the `target` label on the device series. Port `7890` also serves gnmic's `go_` and `process_` series. A `gnmic_target_up` of 0, or a rising `failed_subscribe` counter for one `subscription`, shows a stream that gnmic cannot keep open. A `grpc_code="NotFound"` series that grows means the agent refuses a subscribed path; see [A subscription ends with `NotFound`](#a-subscription-ends-with-notfound).
#### What /metrics shows
Metric names are `gnmi_` followed by the path without list keys, with `/` and `-` turned into `_`. Each list key becomes a label named after its list, for example `interface_name`, `session_address`, `container_name` and `certificate_name`. The BGP neighbour labels are `neighbor_neighbor_address` and `afi_safi_afi_safi_name`. The other list-key labels are `component_name`, `mount_point_name`, `server_address` (NTP), `server_name` (DHCP), `port_name` (PoE), `member_interface` (LACP, next to `interface_name`), `network_instance_name`, `protocol_identifier` and `protocol_name` (BGP). Every series also has `target` (the device), `source` and `subscription_name`. `source` has the same value as `target`. Four devices gave 73 metric names and 2618 series. A fleet of 15 devices with the sample gave 70 metric names and about 6600 series.

| Theme | Metrics (after `gnmi_`) | Notes |
|---|---|---|
| Interface counters | `interfaces_interface_state_counters_{in,out}_{octets,pkts,errors,discards}`, `interface_transitions` | Present for every interface. |
| Unicast, multicast, broadcast, FCS | `..._counters_{in,out}_{unicast,multicast,broadcast}_pkts`, `in_fcs_errors` | Series exist only for ports whose chip reports them. |
| Ethernet errors | `interfaces_interface_ethernet_state_counters_in_{crc_errors,fragment_frames,jabber_frames,oversize_frames,undersize_frames,mac_pause_frames}`, `out_mac_pause_frames` | Same rule. |
| Status as numbers | `interfaces_interface_state_oper_status`, `admin_status` | See the number mapping below. |
| Negotiated link | `interfaces_interface_ethernet_state_negotiated_port_speed` in Mbps (100, 1000, 2500, 10000), `negotiated_duplex_mode` | No series while the link is down. |
| PoE | `interfaces_interface_ethernet_poe_state_{enabled,power_used}`, `mikrotik_monitoring_poe_port_state_{status,voltage,current}` | `power_used` in watts, `voltage` in volts, `current` in amperes. |
| LACP | `lacp_interfaces_interface_members_member_state_{synchronization,collecting,distributing,aggregatable}` | Label `member_interface`. |
| Health | `components_component_state_temperature_instant` (degrees Celsius), `components_component_fan_state_speed` (RPM), `components_component_state_oper_status` (power supplies), `components_component_power_supply_state_input_voltage` (volts) | Only on devices with the sensor. The temperature family also carries SFP module temperature, under the port's `component_name`. Some sensors that exist but read nothing report 0. |
| Transceivers | `components_component_transceiver_state_{present,fault_condition}`, and the DDM leaves `..._transceiver_state_{input_power,output_power,laser_bias_current,supply_voltage}_instant` | Label `component_name`. Power is in dBm, bias current in mA, supply voltage in volts. The DDM series exist only for modules that report diagnostics. The `vendor_rev` leaf was removed from the agent. |
| System | `system_memory_state_{physical,free,used}` in bytes, `system_state_up_time` in nanoseconds, `system_mount_points_mount_point_state_{size,available,utilized,read_only}` (label `mount_point_name`, sizes in megabytes of 10^6 bytes), `system_ntp_servers_server_state_{stratum,offset}` (label `server_address`, offset in nanoseconds) | `stratum` and `offset` appear only for the server the clock is synchronised to. |
| BGP | `network_instances_..._neighbor_state_session_state`, `..._afi_safi_state_prefixes_received`, `mikrotik_monitoring_bgp_sessions_session_state_{messages,bytes}_{sent,received}`, `..._session_state_uptime` | `uptime` is nanoseconds and is absent for a session that is not established. The sample subscribes only to `session-state` and `prefixes` under the neighbour, so `peer-as`, `last-established` and `enabled` are not exported. The message and byte families are counters. |
| Services | `mikrotik_monitoring_dhcp_servers_server_state_leases_{total,bound}` (label `server_name`), `mikrotik_monitoring_conntrack_state_{entries,max_entries}`, `access_points_access_point_ssids_ssid_clients_client_client_rf_state_{rssi,rx_phy_rate,tx_phy_rate}`, `..._client_connection_state_connection_time` | Wi-Fi labels are `access_point_hostname`, `ssid_name` and `client_mac`. `rssi` is in dBm and the phy rates are whole Mbps. `connection_time` is a Unix time in nanoseconds, so `time() - value / 1e9` is the connection age in seconds. |
| Spanning tree | `stp_rstp_interfaces_interface_state_{role,port_state,cost,port_priority,port_num,designated_cost,forward_transisitions,counters_bpdu_sent,counters_bpdu_received}`, `mikrotik_monitoring_stp_interface_state_{topology_changes,discard_transitions,seconds_since_topology_change}` | Label `interface_name` on both, so the two join on `target` and `interface_name`. `role` is 1 root, 2 designated, 3 alternate, 4 backup. `port_state` is 1 disabled, 2 blocking, 3 learning, 4 forwarding. `topology_changes`, `discard_transitions`, `forward_transisitions` and the BPDU families are counters. Subscription `stp`. |
| Descriptions and neighbours | `interfaces_interface_state_description_info`, `lldp_interfaces_interface_neighbors_neighbor_state_info` | Info series with the value 1. The text is in labels: `description`, and `neighbor_system_name` and `neighbor_port_id`. See [Strings as info series](#strings-as-info-series). Subscription `info`. |
| Containers and certificates | `mikrotik_monitoring_containers_container_state_{running,memory_current,cpu_usage,restart_count}` (label `container_name`; memory in bytes, `cpu_usage` in percent), `certificates_certificate_state_days_remaining` (label `certificate_name`) | `days_remaining` is negative once the certificate has expired. |

A family is a counter or a gauge by meaning only. gnmic writes every `gnmi_` family as `untyped`, so Prometheus metadata does not say which. Counters are the `counters_*` families, `interface_transitions`, the BGP message and byte families and `restart_count`. Use `rate()` or `increase()` on those and nothing else. A rate window should be at least four times the sample interval of the subscription. Each series carries `subscription_name`, which tells you the interval.

| `subscription_name` | Interval |
|---|---|
| `counters`, `link`, `bgp` | 30 s |
| `health`, `services`, `stp` | 60 s |
| `slow`, `info` | 300 s |

Prometheus scrapes gnmic every 30 s in the example below, so an interval shorter than that gains nothing.

The processors in the sample turn string enums into numbers, because the gnmic Prometheus output drops string values. The mapping is `oper-status` 1 up, 2 down, 3 testing, 4 unknown, 5 dormant, 6 not present, 7 lower layer down (the SNMP `ifOperStatus` numbers); `admin-status` 1 up, 2 down, 3 testing; BGP `session-state` 1 idle, 2 connect, 3 active, 4 opensent, 5 openconfirm, 6 established; `negotiated-duplex-mode` 1 full, 0 half; LACP `synchronization` 1 in sync, 0 out of sync; transceiver `present` 1 or 0; power supply `oper-status` 1 active, 0 inactive; PoE `status` 1 powered on, 2 waiting for load, 3 disabled, 4 overload, 5 short circuit; spanning tree `role` 1 root, 2 designated, 3 alternate, 4 backup; spanning tree `port-state` 1 disabled, 2 blocking, 3 learning, 4 forwarding. A value not in a table stays a string and is dropped. `negotiated-port-speed` is converted to Mbps.
#### Strings as info series
The sample turns three strings into labels of info series, which have the value 1, the Prometheus convention for text. The `strings-to-info` processor does it, and only for events of the `info` subscription, which holds nothing else. Counter and status events never carry a description or a neighbour label, so a changed description does not create new counter series.

| Metric (after `gnmi_`) | Labels besides `target`, `interface_name` | Source |
|---|---|---|
| `interfaces_interface_state_description_info` | `description` | `/interfaces/interface/state/description`, the RouterOS `comment`. An empty description gives no series. |
| `lldp_interfaces_interface_neighbors_neighbor_state_info` | `neighbor_id`, `neighbor_system_name`, `neighbor_port_id` | `/lldp/interfaces/interface/neighbors/neighbor/state`, one series per neighbour. |

`target` is the device that saw the neighbour and `interface_name` is its local port, so a series reads "device `target`, port `interface_name`, sees `neighbor_system_name` on its port `neighbor_port_id`". `neighbor_id` is the neighbour's MAC address. RouterOS lists neighbours found by MNDP and CDP too, so the series are not limited to LLDP. A neighbour that RouterOS has not seen for 15 minutes disappears with `expiration: 900s`.

To put a description on a series, join on the labels:

```promql
rate(gnmi_interfaces_interface_state_counters_in_octets[5m])
  * on (target, interface_name) group_left (description)
    gnmi_interfaces_interface_state_description_info
```

```promql
gnmi_lldp_interfaces_interface_neighbors_neighbor_state_info{target="switch1"}
```

The join drops ports without a description. When every port must stay in a table, run the queries separately and combine them with the Grafana `merge` transformation.

The processor merges the leaves of one neighbour itself, because gnmic emits one event for each leaf and its `event-merge` processor merges by timestamp alone, which would join different neighbours. A new string needs a new case in the processor. The event below shows the result for one neighbour after `strings-to-info`:

```json
{"name": "info", "tags": {"interface_name": "ether1", "neighbor_id": "00:00:5E:00:53:99", "neighbor_port_id": "sfp1", "neighbor_system_name": "switch2", "target": "switch1"},
 "values": {"/lldp/interfaces/interface/neighbors/neighbor/state/info": 1}}
```

#### Encoding and what gnmic drops
- Both `proto` and `json_ietf` gave the same 73 metric names and 2618 series with the sample processors, on all four devices. JSON_IETF sends `uint64`, `int64` and `decimal64` as strings and gnmic converts numeric strings to floats, so counters stay numeric. The sample uses `proto`, which needs no conversion and carries identities without a module prefix. With `json_ietf` an identity such as `openconfig-if-ethernet:SPEED_10GB` carries its module, which the processor strips.
- Without the processors, both encodings drop every enum, identity and other string, and keep numbers and booleans (as 1 and 0).
- Leaf-lists are dropped. The Wi-Fi `ipv4-address` and the certificate `subject-alt-names` do not appear.
- Other strings, such as vendor names and MAC addresses, are not exported. Interface descriptions and LLDP neighbour names are exported as info series, see below. `strings-as-labels` is off, because it would put every string of every event into labels, and a label that changes creates a new series.
- Prometheus values are 64-bit floats, so a counter above 2^53 loses its last bits.
- Counters are cumulative and reset when RouterOS restarts, so use `rate()` or `increase()`. A base counter reads 0 when RouterOS omits it. Unicast, multicast, broadcast, FCS and the ethernet error counters are absent on chips that do not report them, so do not alert on a missing series.
- `expiration: 900s` keeps a series for fifteen minutes without a sample, longer than the 300 s container and certificate interval. A device that goes away stops being reported after that.
#### Monitoring audit
What the agent exposes for monitoring: interface and ethernet counters, operational and administrative state, negotiated speed and duplex, transceiver presence and fault, PoE power and state, LACP members, temperatures, fans and power supplies, memory, mounts, NTP state, BGP neighbour state, prefix counts and message counters, DHCP lease counts, connection tracking, Wi-Fi clients, container state and certificate expiry. Link flaps are visible as `interface_transitions` and as ON_CHANGE updates of `oper-status`.

What an exporter gets: everything above that is numeric or maps to a number in the sample processors. What it does not get is listed here, with the reason.
- Firewall rule hit counters: a rule has no stable identity (`.id` or a free-text comment), and OpenConfig has no counters for them.
- DHCP pool usage: it needs range arithmetic over multi-range pools and a join to the used addresses.
- The legacy CAPsMAN registration table: the field set differs and the tables are being phased out.
- Queue and fast-path counters, per-port transmit queue drops: the switch chips used here do not report them.
- Optical power and temperature on modules without DDM, and on any module in the lab: the modules tested are passive copper cables, so those leaves are not verified on hardware.
- LACP partner id and key, BGP established transitions, serial numbers, and per-queue or per-VLAN traffic: RouterOS does not report them through REST, or they need another data source.
#### REST load and sample intervals
Every sample of a leaf is one or more REST calls to the device. The audit log records them as `rest_calls` and `rest_ms`. The table comes from four devices sampled at 10 s for three minutes with every theme in the sample subscribed (about 19 samples per stream), taken from the end-of-stream lines. It shows REST calls per sample and the summed call time per sample, with `GNMI_MONITOR_TTL=30s`. With the cache off (`GNMI_MONITOR_TTL=0`) the `link` theme took 7 to 10 calls and `health` 12, and the other themes were unchanged. The cache only saves the `monitor` calls of the `link` and `health` themes.

| Theme | Calls | Router | PoE switch | Access point | 2.5G switch |
|---|---|---|---|---|---|
| `counters` (interfaces and ethernet counters, status) | 6 | 3190 ms | 609 ms | 938 ms | 2331 ms |
| `link` (speed, PoE, LACP) | 5 to 6 | 2040 ms | 397 ms | 636 ms | 1341 ms |
| `health` (components, memory, mounts, NTP) | 11 | 4898 ms | 860 ms | 1550 ms | 3929 ms |
| `bgp` | 6 | 3334 ms | 322 ms | 461 ms | 1731 ms |
| `services` (DHCP, conntrack, Wi-Fi) | 5 | 2080 ms | 245 ms | 330 ms | 1737 ms |
| `slow` (containers, certificates) | 3 | 314 ms | 103 ms | 142 ms | 123 ms |
| `stp` (port role and state, topology changes) | 3 (`interface/bridge`, `interface/bridge/port`, one port `monitor`) | not measured | not measured | not measured | not measured |
| `info` (descriptions, LLDP neighbours) | 2 (`interface`, `ip/neighbor`) | not measured | not measured | not measured | not measured |

Everything at 10 s is about 36 calls per round, or 216 calls a minute per device. The intervals in the sample file lower this to about 60 calls a minute per device (157 to 165 calls over a 161 s run, including the first sample of each stream).

The agent never has more than 2 REST calls open to one device. The limit covers every request and subscription, and Set and gNOI calls, because they share one queue per device. Calls wait in that queue in arrival order, and a call never passes one that arrived before it. The queue exists only while a device has calls open or waiting.

A request's deadline covers its wait in the queue and the call. A call whose deadline ends while it waits leaves the queue and sends nothing. A request without a deadline gets the 10 s call timeout, which starts when the call gets its slot, so queueing never causes a timeout. A request without a deadline waits until its context ends.

- `counters`: 30 s. Counter data is a rate, and 82 interfaces on the router cost 3.2 s of call time per sample.
- `link` and `bgp`: 30 s. Monitor answers are reused for 30 s anyway.
- `health` and `services`: 60 s. Temperatures, memory and lease counts change slowly.
- `stp`: 60 s. A storm lasts minutes, and the port `monitor` costs more than a read.
- `slow`: 300 s. Containers and certificates change in minutes or days.
- `info`: 300 s. Descriptions and neighbours change rarely.
- Anything below 5 s is refused by the agent.

#### CPU is not exported
The agent does not export device CPU. RouterOS `cpu-load` and the per-core `load` in `system/resource/cpu` are short-window readings, so they read the agent's own polling bursts. Two devices were read once a second for 75 s over SSH, with the agent polling throughout. The per-core mean matched `cpu-load` within 1 point in every burst, so per-core load removes none of the distortion.

A subscription that lists `/system/cpus` returns no data. Series from an earlier configuration stay in Prometheus until retention removes them, so `gnmi_system_cpus_cpu_state_total_instant` and `gnmi_system_cpus_cpu_state_hardware_interrupt_instant` can still appear in the name list.

| Device | Series | Median | p90 | Max | Mean |
|---|---|---|---|---|---|
| Router | `cpu-load` | 10 | 25 | 54 | 13.7 |
| Router | mean of cores | 10 | 25.5 | 54.5 | 13.9 |
| Switch | `cpu-load` | 4 | 7 | 46 | 5.4 |
| Switch | mean of cores | 4 | 7.5 | 46 | 5.6 |

Readings of 30 % or more came 6 times on the router and 2 on the switch, about every 15 to 30 s, which is the poll cycle. Between bursts the readings were 5 to 13 % on the router and 2 to 5 % on the switch. A CPU graph built from these values shows the monitoring load, not the device load.

To track the load monitoring puts on a device, use `rest_requests_total` for calls, `rest_request_duration_seconds` for time on the device, `rest_in_flight` for open calls, and `rest_gate_waits_total` with `rest_gate_wait_seconds_total` for calls that queued behind the 2-call limit. See [Agent metrics](#agent-metrics).

## Verify

With [gnmic](https://gnmic.openconfig.net):

```sh
gnmic -a gnmi.example.com:9339 -u alice -p '<password>' get --target switch1 --path /system/config/hostname
gnmic -a gnmi.example.com:9339 -u alice -p '<password>' get --target switch1 \
    --path '/interfaces/interface[name=ether1]/state/counters' --format flat
gnmic -a gnmi.example.com:9339 -u alice -p '<password>' set --target switch1 \
    --update-path '/interfaces/interface[name=ether2]/config/description' --update-value spare \
    --update-path '/interfaces/interface[name=ether2]/config/enabled' --update-value false
gnmic -a gnmi.example.com:9339 -u alice -p '<password>' subscribe --target switch1 \
    --mode stream --stream-mode sample --sample-interval 10s \
    --path '/interfaces/interface/state/counters/in-octets'
```

`alice` is a RouterOS user on `switch1`. The same name and password must work on each device you target.

## Gotchas and debugging

### A request fails with `500 not allowed (9)`

**Symptom.** The device answers `500 not allowed (9)`, sometimes only some of the time.
**Cause.** The user's group lacks the `api` policy. A REST login opens an internal API session, and an existing session keeps working until the inactivity timeout.
**Fix.** Add `api` to the group, and restrict the user and the `api` service with `address=`. See [Requirements](#requirements).

### A subscription ends with `NotFound`

**Symptom.** Some series of a gnmic subscription stop, while others in the same subscription keep arriving. `gnmic_subscribe_number_of_failed_subscribe_request_messages_total` and `mikrotik_gnmi_rpc_requests_total{code="NotFound",rpc="/gnmi.gNMI/Subscribe"}` keep rising. Typical case: after the agent dropped `/system/cpus`, a `health` subscription that still lists it lost `system_state_up_time`, the mount point families and the NTP families, which sit after it in the path list, and kept only `/components` and `/system/memory`.
**Cause.** The agent samples the paths of a stream one after another, in the order given, and ends the stream with the first error. A path it does not serve returns `NotFound`, so the paths after it never arrive, and gnmic reconnects and repeats. The case above was reproduced on a live fleet and in a test: a stream of `/system/memory`, `/system/cpus` and `/system/state/up-time` delivers the memory update, then ends with `path /system/cpus is not supported`, and no up-time update follows. The running gnmic still listed `/system/cpus` because the configuration that removed it had not been deployed.
**Fix.** Remove the path from the gnmic configuration and deploy it. Compare the running configuration (`GET /api/v1/config/subscriptions` on the api-server) with `examples/gnmic/gnmic.yaml`. Series gnmic has already exported stay in Prometheus for 15 minutes (`expiration: 900s`) and then disappear.

### A mistyped target gives `PermissionDenied`

**Symptom.** A typo in the target returns `PermissionDenied`, not `NotFound`.
**Cause.** A wildcard DNS record resolves the name to an address outside `ALLOW_CIDRS`.
**Fix.** Remove the wildcard record or accept the code. See [DNS](#dns).

### Clients report `unable to get local issuer certificate`

**Symptom.** A client cannot verify the agent's certificate.
**Cause.** The certificate file has an incomplete chain. Let's Encrypt's current hierarchy needs two intermediates so that clients holding only an ISRG root can verify it.
**Fix.** Serve the full chain, leaf first. `fullchainN.pem` from certbot has it. See [Fixed files](#fixed-files).

### Set is refused with a guard message

**Symptom.** A Set that changes an address, a VLAN interface or a static route is refused.
**Cause.** The change touches an address the agent uses to reach the device, or its subnet. A default route in `main` always contains one.
**Fix.** Change it on the device. See [Safety guards](#safety-guards).

### A Set fails half way

**Symptom.** Some changes of a Set are applied and a later one fails.
**Cause.** RouterOS has no transaction across calls. The agent validates the whole request first, so a failure while writing is not rolled back.
**Fix.** Read the state, then repeat the missing changes.

### A leaf-list set with gnmic loses its brackets

**Symptom.** `--update-value` writes one string instead of a list.
**Cause.** gnmic splits the argument on commas and drops the brackets.
**Fix.** Use `--update 'path:::json:::["a","b"]'`.

### An ON_CHANGE subscription misses a change

**Symptom.** A change that reverts quickly is not reported, or counters report on every sample.
**Cause.** ON_CHANGE is sampled every `GNMI_ONCHANGE_INTERVAL`, not pushed. Counters change on every sample.
**Fix.** Subscribe to state leaves such as `oper-status`, not counters. Lower `GNMI_ONCHANGE_INTERVAL`, not below `5s`.

### `/stp/rstp/state` is missing or lags

**Symptom.** The bridge-level spanning tree leaves are absent, or up to 30 seconds old.
**Cause.** They are listed only when exactly one enabled bridge runs RSTP. The answer of the RouterOS `monitor` command is cached for `GNMI_MONITOR_TTL`.
**Fix.** Read the per-port data instead, or set `GNMI_MONITOR_TTL=0`.

### Prometheus shows no series for a string or a leaf-list

**Symptom.** Vendor names, MAC addresses, Wi-Fi `ipv4-address` and `subject-alt-names` are not in `/metrics`.
**Cause.** The gnmic Prometheus output drops strings and leaf-lists. The sample processors turn the listed enums into numbers, and `strings-to-info` turns interface descriptions and LLDP neighbour names into info series.
**Fix.** Add a processor for the enum, extend `strings-to-info` for a string that must reach Prometheus, or read the value with a Get. See [Encoding and what gnmic drops](#encoding-and-what-gnmic-drops).

### Alerts fire on a missing counter

**Symptom.** An alert on a unicast, multicast, broadcast, FCS or ethernet error counter fires on some devices.
**Cause.** The switch chip does not report those counters, so the series does not exist.
**Fix.** Do not alert on a missing series.

### Device CPU rises during monitoring

**Symptom.** The device CPU rises while subscriptions run.
**Cause.** Every sample is one or more REST calls.
**Fix.** Use the sample intervals in the sample `gnmic.yaml` and keep each interval at 5 seconds or more. Check `rest_requests_total` and `rest_gate_waits_total` for the target. See [REST load and sample intervals](#rest-load-and-sample-intervals).

### The metrics endpoints answer without authentication

**Symptom.** Anyone who reaches `:9340` or gnmic's `:7890` can read metrics, and gnmic's API can add and remove targets.
**Cause.** Neither endpoint has authentication.
**Fix.** Firewall both to the monitoring host.

## Related

- [RouterOS container documentation](https://help.mikrotik.com/docs/display/ROS/Container)
- [mikrotik-certbot-multidevice](https://github.com/n4tash4/mikrotik-certbot-multidevice): certificate renewal for the agent
