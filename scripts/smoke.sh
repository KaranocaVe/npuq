#!/usr/bin/env bash
set -euo pipefail

binary=$(realpath "${1:?usage: smoke.sh /path/to/npuq}")
tmp=$(mktemp -d /tmp/npuq-smoke.XXXXXXXX)
daemon=
cleanup() {
  if [[ -n "$daemon" ]]; then
    kill "$daemon" 2>/dev/null || true
    wait "$daemon" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'cat "$tmp/daemon.log" >&2' ERR
cd "$tmp"
export NPUQ_SOCKET="$tmp/run/npuq.sock"
cat > npu-smi <<'TOOL'
#!/bin/sh
if [ "$2" = -m ]; then
  printf '0 0 3 Ascend 910B3\n1 0 6 Ascend 910B3\n'
  exit
fi
printf '| NPU Name | Health | Power(W) Temp(C) Hugepages-Usage(page) |\n'
printf '| Chip | Bus-Id | AICore(%%) Memory-Usage(MB) HBM-Usage(MB) |\n'
printf '| 0 910B3 | OK | 88.2 34 0 / 0 |\n| 0 | 0000:0E:00.0 | 0 0 / 0 3519 / 65536 |\n'
printf '| 1 910B3 | OK | 90.0 33 0 / 0 |\n| 0 | 0000:10:00.0 | 67 0 / 0 10240 / 65536 |\n'
printf '| NPU     Chip | Process id | Process name | Process memory(MB) |\n'
printf '| No running processes found in NPU 0 |\n'
if [ -e "${0%/*}/busy" ]; then
  printf '| 1 0 | 123 | external | 1 |\n'
else
  printf '| No running processes found in NPU 1 |\n'
fi
TOOL
chmod +x npu-smi
cat > env.sh <<'ENV'
export ASCEND_RT_VISIBLE_DEVICES=42 ASCEND_DEVICE_ID=42 ASCEND_CUSTOM_OPP_PATH=custom
ENV

start() {
  "$binary" serve --group '' --state-dir "$tmp/state" --npu-smi "$tmp/npu-smi" --poll-interval 100ms >> daemon.log 2>&1 &
  daemon=$!
  for _ in {1..100}; do
    if "$binary" queue --json > queue.json 2>/dev/null; then return; fi
    kill -0 "$daemon"
    sleep 0.05
  done
  return 1
}
assert_json() {
  python3 -c "import json, sys; data=json.load(sys.stdin); assert ($1), data"
}
job_id() {
  python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
}

touch busy
start
"$binary" doctor --npu-smi "$tmp/npu-smi" | grep -F 'device 6: health=OK occupied=true' > /dev/null
cat > print-masked.sh <<'JOB'
printf "%s\n" "$ASCEND_RT_VISIBLE_DEVICES:$NPUQ_DEVICE_IDS:$ASCEND_CUSTOM_OPP_PATH:${ASCEND_DEVICE_ID-unset}"
JOB
cat > print-explicit.sh <<'JOB'
printf "%s\n" "${ASCEND_RT_VISIBLE_DEVICES-unset}:$NPUQ_DEVICE_IDS"
JOB
submit_masked() {
  "$binary" submit --cards 2 --time-limit 20s --env-script env.sh --request-id retry-once --json -- /bin/bash print-masked.sh | job_id
}
head=$(submit_masked)
same=$(submit_masked)
[[ "$head" == "$same" ]]
if "$binary" submit --cards 1 --time-limit 20s --request-id retry-once --no-env -- true; then
  exit 1
fi
next=$("$binary" submit --devices 3 --device-mode explicit --env-script env.sh --time-limit 20s --json -- /bin/bash print-explicit.sh | job_id)
"$binary" queue --json | assert_json 'len(data["jobs"]) == 2 and all(j["state"] == "queued" for j in data["jobs"]) and "behind" in data["jobs"][1]["wait_reason"]'
rm busy
"$binary" wait "$head" --timeout 10s --json | assert_json 'data["state"] == "succeeded" and data["devices"] == [3,6]'
"$binary" wait "$next" --timeout 10s --json | assert_json 'data["state"] == "succeeded"'
[[ "$("$binary" logs "$head" --tail 1)" == "3,6:3,6:custom:unset" ]]
[[ "$("$binary" logs "$next")" == "unset:3" ]]

job=$("$binary" submit --devices 3 --no-env --time-limit 20s --json -- /bin/bash -c   'touch started; while [ ! -e finish ]; do sleep 0.1; done; echo survived' | job_id)
for _ in {1..100}; do
  [[ ! -e started ]] || break
  sleep 0.05
done
[[ -e started ]]
kill -KILL "$daemon"
wait "$daemon" 2>/dev/null || true
daemon=
start
"$binary" status "$job" --json | assert_json 'data["state"] == "running"'
touch finish
"$binary" wait "$job" --timeout 10s --json | assert_json 'data["state"] == "succeeded"'
[[ "$("$binary" logs "$job")" == survived ]]

job=$("$binary" submit --devices 3 --no-env --time-limit 300ms --json -- sleep 10 | job_id)
if "$binary" wait "$job" --timeout 10s --json > result.json; then
  exit_code=0
else
  exit_code=$?
fi
[[ "$exit_code" == 124 ]]
assert_json 'data["state"] == "timed_out"' < result.json
touch busy
job=$("$binary" submit --devices 6 --no-env --time-limit 20s --json -- false | job_id)
"$binary" cancel "$job" --json | assert_json 'data["state"] == "cancelled"'
job=$("$binary" submit --devices 3 --no-env --time-limit 20s --json -- /bin/bash -c   'touch cancel-ready; exec sleep 20' | job_id)
for _ in {1..100}; do
  [[ ! -e cancel-ready ]] || break
  sleep 0.05
done
[[ -e cancel-ready ]]
"$binary" cancel "$job"
if "$binary" wait "$job" --timeout 10s --json > result.json; then
  exit_code=0
else
  exit_code=$?
fi
[[ "$exit_code" == 130 ]]
assert_json 'data["state"] == "cancelled"' < result.json
python3 - <<'PY_STATS'
import json
import os
import socket

def call(**request):
    with socket.socket(socket.AF_UNIX) as conn:
        conn.connect(os.environ["NPUQ_SOCKET"])
        conn.sendall(json.dumps(request).encode() + b"\n")
        response = json.load(conn.makefile())
        assert "error" not in response, response
        return response

def queue(include_stats):
    return call(op="queue", include_stats=include_stats)["queue"]

plain_queue = queue(False)
assert "stats" not in plain_queue
card3, card6 = plain_queue["cards"]
assert card3["id"] == 3 and card3["telemetry"]["core_percent"] == 0, card3
assert card6["id"] == 6 and card6["telemetry"] == {
    "core_percent": 67, "temperature_c": 33, "hbm": {"used_mib": 10240, "total_mib": 65536}
}, card6
stats = queue(True)["stats"]
assert stats["succeeded"] == 3 and stats["timed_out"] == 1 and stats["cancelled"] == 2, stats
assert stats["started"] == 5 and stats["mean_wait_ns"] >= 0, stats

first = call(op="history", history={"limit": 3})["history"]
second = call(op="history", history={"before_id": first["next_id"], "mine": True})["history"]
recent = first["jobs"] + second["jobs"]
assert len({job["id"] for job in recent}) == len(recent) == 6, recent
assert all("spec" not in job and "message" not in job for job in recent), recent
cancelled = call(op="history", history={"state": "cancelled"})["history"]["jobs"]
assert len(cancelled) == 2 and all(job["state"] == "cancelled" for job in cancelled), cancelled
for days, bucket_count in [(1, 6), (7, 7)]:
    buckets = call(op="trend", trend={"days": days, "mine": True})["trend"]["buckets"]
    assert len(buckets) == bucket_count, buckets
    for state in ("succeeded", "failed", "cancelled", "timed_out", "lost"):
        assert sum(bucket[state] for bucket in buckets) == stats[state], buckets
    per_card = call(op="card-stats", card_stats={"days": days, "mine": True})["card_stats"]["devices"]
    assert [card["id"] for card in per_card] == [3, 6], per_card
    card3, card6 = per_card
    assert card3["succeeded"] == 3 and card3["timed_out"] == 1 and card3["cancelled"] == 1, card3
    assert card6["succeeded"] == 1 and card6["cancelled"] == 0, card6
    assert all(card["runtime_ns"] > 0 for card in per_card), per_card
PY_STATS
printf 'Scheduler smoke test passed\n'
