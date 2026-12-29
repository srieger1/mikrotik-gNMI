#!/usr/bin/env bash
# Latency and REST-load comparison: the agent with the RouterOS API (listen,
# live tables) against the same agent on REST only (ROUTEROS_API_PORT=off).
#
# Needs: a running agent with the API on $API_GNMI (the lab one), a RouterOS
# device reachable as $TARGET.$DOMAIN, the agent image $IMAGE, and docker.
# Starts a second, REST-only agent as container $REST_NAME for the baseline
# and removes it at the end. Changes are made over the device API as $USER.
#
#   ROS_PASSWORD=... GNMI_PASSWORD=... LAB=/path/to/lab eval/run-latency.sh
#   QUICK=1 ... eval/run-latency.sh      # a few changes per run, to try it
#
# Results: eval/results/<timestamp>/{summary.tsv,*.csv,env.txt}
set -euo pipefail

# A suspend in the middle ruins the run: on resume the CHR's watchdog sees the
# time jump and reboots RouterOS. Hold off sleep and the lid switch meanwhile.
if [ -z "${BENCH_INHIBITED:-}" ] && command -v systemd-inhibit >/dev/null; then
  exec env BENCH_INHIBITED=1 systemd-inhibit --what=sleep:idle:handle-lid-switch \
    --who=gnmi-bench --why="latency measurement" "$(realpath "$0")" "$@"
fi
cd "$(dirname "$0")/.."

LAB=${LAB:?set LAB to the lab directory (certs/, gnmi-hosts)}
TARGET=${TARGET:-ros}
DOMAIN=${DOMAIN:-ros-lab.local}
USER_NAME=${USER_NAME:-alice}
CA=${CA:-$LAB/certs/ca.crt}
API_ADDR=${API_ADDR:-172.20.20.10:8080}      # device api-ssl, for making changes
API_GNMI=${API_GNMI:-localhost:9339}         # agent with the API
API_METRICS=${API_METRICS:-http://localhost:9340/metrics}
REST_GNMI=${REST_GNMI:-localhost:9341}       # REST-only agent, started here
REST_METRICS=${REST_METRICS:-http://localhost:9342/metrics}
REST_NAME=${REST_NAME:-gnmi-bench-rest}
REST_IP=${REST_IP:-172.20.20.21}
NETWORK=${NETWORK:-clab}
ALLOW=${ALLOW:-172.20.20.0/24}
IMAGE=${IMAGE:-mikrotik-gnmi:amd64}
QUICK=${QUICK:-0}
: "${ROS_PASSWORD:?}" "${GNMI_PASSWORD:?}"
export ROS_PASSWORD GNMI_PASSWORD

OUT=eval/results/$(date +%Y%m%d-%H%M%S)
mkdir -p "$OUT" eval/.out
BENCH=eval/.out/gnmi-bench

if command -v go >/dev/null; then
  CGO_ENABLED=0 go build -o "$BENCH" ./eval/gnmi-bench
else
  mkdir -p "$HOME/.cache/gomod-docker"
  docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp -e GOCACHE=/gocache/build -e GOMODCACHE=/gocache/mod \
    -e GOFLAGS=-buildvcs=false -e CGO_ENABLED=0 -v "$HOME/.cache/gomod-docker:/gocache" -v "$PWD:/src" -w /src \
    golang:1.27-alpine go build -o "$BENCH" ./eval/gnmi-bench
fi

docker rm -f "$REST_NAME" >/dev/null 2>&1 || true
REST_MPORT=${REST_METRICS##*:}; REST_MPORT=${REST_MPORT%%/*}
docker run -d --name "$REST_NAME" --network "$NETWORK" --ip "$REST_IP" \
  -e TARGET_DOMAIN="$DOMAIN" -e ALLOW_CIDRS="$ALLOW" -e ROUTEROS_CA_FILE=/certs/ca.crt \
  -e ROUTEROS_API_PORT=off -e METRICS_LISTEN=:9340 \
  -v "$LAB/certs/tls.crt:/certs/tls.crt:ro" -v "$LAB/certs/tls.key:/certs/tls.key:ro" \
  -v "$LAB/certs/ca.crt:/certs/ca.crt:ro" -v "$LAB/gnmi-hosts:/etc/hosts:ro" \
  -p "${REST_GNMI##*:}:9339" -p "$REST_MPORT:9340" "$IMAGE" >/dev/null
trap 'docker rm -f "$REST_NAME" >/dev/null 2>&1 || true' EXIT
sleep 2

{
  echo "date: $(date -Iseconds)"
  echo "host: $(uname -srm)"
  echo "image: $IMAGE $(docker image inspect -f '{{.Id}}' "$IMAGE")"
  echo "commit: $(git rev-parse --short HEAD) ($(git branch --show-current))"
  echo "device: $TARGET.$DOMAIN api $API_ADDR"
  echo "quick: $QUICK"
} > "$OUT/env.txt"

# scale N for a quick try
n() { if [ "$QUICK" = 1 ]; then echo $(( ($1 + 9) / 10 )); else echo "$1"; fi; }
d() { if [ "$QUICK" = 1 ]; then echo 15s; else echo "$1"; fi; }

run() { # label gnmi metrics scenario args...
  local label=$1 gnmi=$2 metrics=$3 scenario=$4; shift 4
  echo ">>> $label $scenario $*"
  "$BENCH" -gnmi "$gnmi" -metrics "$metrics" -target "$TARGET" -user "$USER_NAME" -ca "$CA" -api "$API_ADDR" \
    -label "$label" -scenario "$scenario" -csv "$OUT/$label-$scenario$RUN_SUFFIX.csv" -summary "$OUT/summary.tsv" "$@"
}

# ON_CHANGE, changes spaced 1-2 s: what the API gives, and what REST polling
# (10 s) loses at the same pace.
RUN_SUFFIX=-fast run api  "$API_GNMI"  "$API_METRICS"  mtu      -n "$(n 200)" -gap-min 1s -gap-max 2s
# The same changes seen by a plain /interface/listen, without the agent: the
# share of the latency that RouterOS adds before any agent sees a change.
RUN_SUFFIX=      run device "" "" listen-raw -n "$(n 200)" -gap-min 1s -gap-max 2s
RUN_SUFFIX=-fast run rest "$REST_GNMI" "$REST_METRICS" mtu      -n "$(n 40)"  -gap-min 1s -gap-max 2s
# ON_CHANGE, changes spaced 11-13 s (longer than the poll interval), so REST
# sees each one and its latency can be measured.
RUN_SUFFIX=-slow run rest "$REST_GNMI" "$REST_METRICS" mtu      -n "$(n 30)"  -gap-min 11s -gap-max 13s
RUN_SUFFIX=      run api  "$API_GNMI"  "$API_METRICS"  hostname -n "$(n 100)" -gap-min 1500ms -gap-max 2500ms
RUN_SUFFIX=-slow run rest "$REST_GNMI" "$REST_METRICS" hostname -n "$(n 30)"  -gap-min 11s -gap-max 13s
# SAMPLE on counters: 1 s from live tables, 5 s (the REST minimum) over REST.
RUN_SUFFIX=-1s   run api  "$API_GNMI"  "$API_METRICS"  sample   -sample-interval 1s -duration "$(d 120s)"
RUN_SUFFIX=-5s   run rest "$REST_GNMI" "$REST_METRICS" sample   -sample-interval 5s -duration "$(d 120s)"
RUN_SUFFIX=-5s   run api  "$API_GNMI"  "$API_METRICS"  sample   -sample-interval 5s -duration "$(d 120s)"

echo
column -t -s $'\t' "$OUT/summary.tsv"
echo "results in $OUT"
