# RouterOS API push for mikrotik-gNMI: state and measurements

Evaluation notes for the `listen` branch of this fork. They live on the
`listen-eval` branch with the measurement tool (`eval/`) and are not meant
for an upstream pull request.

## Summary

Upstream mikrotik-gNMI answers every gNMI request from the RouterOS REST API.
REST cannot push, so ON_CHANGE is a 10 s poll (at least 5 s) and SAMPLE
cannot go below 5 s. The `listen` branch adds the RouterOS API (api-ssl) as
a second channel, one session per subscribe stream, opened with the caller's
credentials:

- **ON_CHANGE through `<menu>/listen`.** RouterOS pushes a sentence for each
  changed record. The agent then samples the subscription (REST, as before)
  and the existing diff decides what is sent.
- **Live tables through `<menu>/print =interval=`.** RouterOS reprints the
  whole menu every interval. The agent keeps the last complete print and
  samples read it instead of REST. This serves SAMPLE subscriptions (down to
  1 s, with no REST at all) and ON_CHANGE on singletons, which have no listen.
- **Fallback.** Without the API, or for a menu that refuses, the stream uses
  REST as before. ON_CHANGE also keeps its poll as a safety net.

Measured on a CHR 7.24.8 (run `eval/results/20261229-190255`), the API brings
ON_CHANGE from a median of about 4.5 s (up to 10 s) down to 255 ms, of which
about 200 ms is RouterOS itself. At a change every 1–2 s, REST polling missed
85 % of the changes; the API none. SAMPLE on counters runs at 1 s, with no REST
request at all.


## State of the fork

| Branch | Content |
|---|---|
| `listen` | the feature: `internal/rosapi` (API client, fake server for tests), `routeros.Client.API`, `model.Resources`, `gnmisrv/listen.go` + `live.go`, `ROUTEROS_API_PORT`, `cmd/ros-listen`, README |
| `listen-eval` | `listen` + this file + `eval/` (measurement tool, script, results) |

Known gaps, accepted for the proof of concept:

- No reconnect: if the API session drops, the stream continues on REST
  polling until the client resubscribes.
- A listen event still triggers a REST read of the menus the subscription
  reads (one GET per change in the `mtu` scenario). The listen sentence
  carries the record and could be used directly.
- ON_CHANGE keeps polling every `GNMI_ONCHANGE_INTERVAL` (default 10 s) as
  the fallback for counters and a lost session. For singletons with a live
  table the poll reads the table, so it costs no REST.
- The 50 ms debounce after a listen event is a constant (`listenDebounce`).
- Not yet run on hardware. The ARMv5 image for the hEX E50UG (EN7562CT) is
  built (`./build.sh arm32`) but untested.

## What RouterOS offers (7.24.8, CHR)

Found with `cmd/ros-listen` (`-raw` runs any command):

| Command | Behaviour |
|---|---|
| `<menu>/listen` on list menus (`interface`, `interface/bridge`, `ip/address`, `ipv6/address`, `ip/route`, `ip/arp`, `interface/bridge/port`, `interface/vlan`, `interface/ethernet`) | one `!re` per changed record with all its properties; a removed record as `.dead=true`. A change that adds an address also reports the connected route and the interface. |
| `<menu>/listen` on singletons (`system/identity`, `system/clock`, `system/resource`, `ip/dns`, `system/ntp/client`) | refused: `!trap unknown parameter follow-only` |
| counters (`rx-byte`, `tx-byte`, ...) | no listen event when they change |
| `<menu>/print =interval=<d>` | reprints the whole menu every `d` as a new `.section`, the same fields as REST; works for lists and singletons; an empty menu answers `!empty` each interval; intervals below 1 s work (200 ms tried), but the CHR updates interface counters about once a second |
| `interface/monitor-traffic` | rates (`rx-bits-per-second`, ...) every second, not the cumulative counters OpenConfig defines |
| `interface/ethernet/print =stats=` | empty on the CHR (virtio has no Ethernet statistics) |

## Setup

- Host: AMD Ryzen 7 PRO 7840U, 16 threads, NixOS (Linux 7.3), Docker.
- Device: RouterOS CHR 7.24.8 in containerlab 0.83 (`vrnetlab/mikrotik_routeros:7.24.8-amd64`,
  QEMU with KVM, 256 MB). REST on 443; api-ssl on 8080, because vrnetlab
  forwards only a fixed list of ports into the VM.
- Agents: the same image (`listen-eval` build, amd64) twice on the
  containerlab management network: `api` with `ROUTEROS_API_PORT=8080`, and
  `rest` with `ROUTEROS_API_PORT=off` (upstream behaviour:
  `GNMI_ONCHANGE_INTERVAL` 10 s, SAMPLE at least 5 s).
- Client and change maker: `eval/gnmi-bench` on the host, same clock for
  changes and updates.

## Method

`eval/run-latency.sh` runs `eval/gnmi-bench` scenarios one after the other:

- **mtu**: ON_CHANGE on `/interfaces/interface[name=bench0]/config/mtu`. The
  tool creates bridge `bench0` and sets a unique MTU (1280+i) per change over
  its own API session.
- **listen-raw**: the same changes, observed by a plain `/interface/listen`
  on a second API session, without any agent. This isolates the delay
  RouterOS adds before anything can see the change.
- **hostname**: ON_CHANGE on `/system/config/hostname`; sets `bench-<i>`.
- **sample**: SAMPLE on `/interfaces/interface[name=ether1]/state/counters/in-octets`
  for 120 s; reports the gaps between updates.

Latency is the arrival of the gNMI update carrying the change's value minus
the moment the device answered `!done` to the change. Because every value is
unique, each update maps to one change. A change whose value never arrives
is *missed*: it was overwritten before the agent sampled. Pauses between
changes are uniform random, so changes do not lock to the poll phase: 1–2 s
(fast), 11–13 s for REST (slower than the poll, so every change can be seen),
1.5–2.5 s for the hostname with the API. REST requests come from each agent's
`mikrotik_gnmi_rest_requests_total`.

## Results

Run `eval/results/20261229-190255` (2026-12-29). Latencies in ms from the
device's `!done` to the gNMI update; for `sample`, the gaps between updates.

| Agent | Scenario | Pace | n | seen | missed | min | p50 | p90 | p99 | max | mean | REST req/min |
|---|---|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|
| (none) | listen-raw | 1–2 s | 200 | 200 | 0 | 191 | 202 | 203 | 204 | 204 | 200 | – |
| api | mtu | 1–2 s | 200 | 200 | 0 | 240 | 255 | 257 | 260 | 263 | 253 | 40.0 |
| rest | mtu | 1–2 s | 40 | 6 | **34** | 502 | 783 | 1519 | 1519 | 1519 | 934 | 6.0 |
| rest | mtu | 11–13 s | 30 | 30 | 0 | 620 | 4528 | 9365 | 9906 | 9906 | 5292 | 6.0 |
| api | hostname | 1.5–2.5 s | 100 | 100 | 0 | 82 | 592 | 993 | 1063 | 1073 | 595 | 0.0 |
| rest | hostname | 11–13 s | 30 | 30 | 0 | 281 | 4295 | 8931 | 9875 | 9875 | 4918 | 6.0 |
| api | sample 1 s | 120 s | 121 | | | 986 | 1000 | 1002 | 1007 | 1014 | 1000 | 0.0 |
| rest | sample 5 s | 120 s | 24 | | | 4899 | 5000 | 5005 | 5095 | 5095 | 5000 | 12.5 |
| api | sample 5 s | 120 s | 25 | | | 4996 | 5000 | 5002 | 5003 | 5003 | 5000 | 0.0 |

(`sample 1 s` over REST is not possible: the REST agent refuses intervals
below 5 s.)


### Reading the numbers

- **RouterOS sets the floor.** A plain `/interface/listen` sees a change
  200 ms (p50 202, p99 204) after the device confirmed it, very constant.
  The agent adds about 53 ms on top (p50 255 vs 202): the 50 ms debounce,
  one REST read and the gNMI send. Lowering `listenDebounce` would bring the
  agent close to the device floor, at the cost of more samples for commands
  that touch several menus.
- **Polling loses state, not just time.** At a change every 1–2 s the REST
  agent saw 6 of 40 values; each poll reports only the value current at that
  moment. With listen every intermediate value was reported (200 of 200).
  For a digital twin that replays or mirrors configuration, this is the more
  important difference.
- **Polling latency is the poll phase.** With changes slower than the poll
  (11–13 s), REST saw every change, with latency spread uniformly between 0
  and the 10 s interval (p50 4.5 s, max 9.9 s), as expected.
- **Singletons via live print.** The hostname has no listen; printed every
  second, its latency spreads between 0 and about 1 s (p50 592, max 1073 ms
  = interval + debounce + read), and the fallback poll reads the table, so
  there were no REST requests at all.
- **SAMPLE.** With live tables the updates come at the requested interval
  with ±15 ms jitter at 1 s, and no REST request. Over REST the same
  subscription at 5 s costs 12.5 requests per minute and per subscription.
  2 of 120 one-second samples repeated the previous counter value: the CHR
  refreshes interface counters about once per second, so 1 s is the useful
  lower bound there.
- **REST cost of listen.** In the API agent each listen event still triggers
  one REST read (200 requests for 200 changes, i.e. 40/min at this pace),
  while the REST agent costs a constant 6/min per ON_CHANGE subscription.
  The API agent's REST load grows with the change rate instead of with time;
  reading the record from the listen sentence (or a live table) would make it
  zero.

### Threats to validity

- One device, a CHR (x86, KVM, 1 vCPU, 256 MB) on a laptop; no hardware
  router, no load on the device apart from the measurement.
- Changes and updates are timestamped on the same host clock, so there is no
  clock skew, but the latency includes the host's network path into the VM.
- The changes come from another API session; a change made in Winbox, the
  console or by a routing protocol may reach listen differently.
- The CHR rebooted itself in a first attempt: the laptop suspended in the
  middle (lid closed), and after resume RouterOS reported "router was
  rebooted without proper shutdown". The script now holds off sleep with
  `systemd-inhibit`; the run reported here had no reboot.
- The agent image was built from the `listen` branch (`4fb5f41`); `env.txt`
  records the commit of the measurement tool.


## Reproduce

```sh
# lab: containerlab deploy -t mikrotik.clab.yml; ./setup-ros.sh
LAB=/path/to/lab ROS_PASSWORD=... GNMI_PASSWORD=... eval/run-latency.sh
QUICK=1 ...                       # about 3 minutes, a tenth of the changes
```

The script starts the REST-only agent as container `gnmi-bench-rest`
(gNMI on 9341, metrics on 9342) and removes it at the end. Results go to
`eval/results/<timestamp>/`: `summary.tsv` (one line per run), one CSV per
run with every change (`sent`, `done`, `arrived` in Unix ns, latency) or
every update (sample), and `env.txt`.
