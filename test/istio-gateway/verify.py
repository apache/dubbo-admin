# Licensed to the Apache Software Foundation (ASF) under one
# or more contributor license agreements. See the NOTICE file
# distributed with this work for additional information
# regarding copyright ownership. The ASF licenses this file
# to you under the Apache License, Version 2.0 (the
# "License"); you may not use this file except in compliance
# with the License. You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied. See the License for the
# specific language governing permissions and limitations
# under the License.

"""Offline assertions for the stock Istio gateway probe. Run with Python 3 without -O."""

import json
import sys
from pathlib import Path

if not __debug__:
    raise RuntimeError("Assertions required")
out = Path(sys.argv[1])


def read(name):
    return json.loads((out / (name + ".json")).read_text())


def triple(r):
    return next(t for k, t in r["targets"].items() if k.startswith("tri://"))


state = read("state")
ips = state["ips"]
provider = "dg-" + state["id"] + "-b"
src = read("separate-sources")
assert list(src["ready"].values()) == [ips["v1"]] and src["nacos"] == [ips["v2"]]
assert ips["v2"] in read("withdrawn-sources")["ready"].values()
assert read("withdrawn-sources")["nacos"] == [] and read("restored-sources")["nacos"] == [ips["v2"]]
runtime = read("runtime")
assert runtime["v1"] == runtime["v2"] == runtime["client"][:-1]
assert runtime["client"][-1].startswith(state["adapter"])
initial = read("initial-objects")
assert initial == read("separate-objects") == read("restored-objects")
assert all(ips[name] not in json.dumps(initial[-3:]) for name in ("v1", "v2"))
listeners = (out / "gateway-listeners.txt").read_text()
assert all(
    o["spec"]["hosts"][0] in listeners
    for o in initial
    if o["kind"] == "VirtualService" and o["metadata"]["namespace"] == provider
)
summary = {}
groups = [
    [
        "mixed",
        "withdrawn",
        "restored",
        "bad-san-recovery",
        "direct-injection-recovery",
        "no-gateway-recovery",
        "separate",
    ],
    ["cold"],
    ["vip", "vip-recovered", "roll"],
]
starts = set()
for group in groups:
    start = read(group[0] + "-inspect")["process_start_ms"]
    starts.add(start)
    for stage in group:
        status = read(stage + "-inspect")
        assert status["process_start_ms"] == start
        if status["connection"] != "READY":
            print(stage, "ADS state at sample:", status["connection"], file=sys.stderr)
            assert status["connection"] == "BACKOFF"
            assert any(
                read(later + "-inspect")["connection"] == "READY" for later in group[group.index(stage) + 1 :]
            )
        target = triple(status)
        versions = {"v1"} if stage == "withdrawn" else {"v1", "v2"}
        assert target["available_instances"] == len(versions) and target["metadata_successes"] >= len(
            versions
        )
        assert len({i["cluster"] for i in target["instances"]}) == len(versions)
        address = state["vip"] if group[0] == "vip" else ips["bridge"]
        for i in target["instances"]:
            assert i["host"] == address and i["workload_port"] == 15443
            c = i["cluster"]
            tls = status["accepted_clusters"][c]["tls"]
            assert (
                tls["enabled"]
                and tls["san_matchers"][0]["pattern"]
                == "spiffe://cluster.local/ns/" + provider + "/sa/provider"
            )
            assert status["accepted_endpoints"][c]["endpoint_count"] == 1
        statuses = [v["status"] for k, v in status["resources"].items() if "7070" in k]
        assert statuses == ["ACKED"] * (2 + len(versions) * 2), (stage, statuses)
        summary[stage] = {}
        for method, count in (("echo", 40), ("async", 20), ("stream", 10)):
            r = read(stage + "-" + method)
            assert r["status"] == "OK" and r["calls"] == count and not r["errors"]
            values = r["values"]
            if method == "stream":
                assert len(values) == 3 * count
                for j in range(0, len(values), 3):
                    v = values[j].split(":")[0]
                    assert values[j : j + 3] == [v + ":bridge:" + str(k) for k in range(3)]
                values = [s[:-2] for s in values[::3]]
            assert len(values) == count and set(values) <= {v + ":bridge" for v in versions}
            if method == "echo":
                assert len(set(values)) == len(versions)
            summary[stage][method] = {v: values.count(v + ":bridge") for v in ("v1", "v2")}
assert len(starts) == 3
assert read("roll")["ready"] == [ips["bridge4"]] and ips["bridge4"] != ips["bridge3"]
assert read("vip-down-inspect")["process_start_ms"] == read("roll-inspect")["process_start_ms"]
assert read("outage-inspect")["process_start_ms"] == read("cold-inspect")["process_start_ms"]
assert read("outage")["deleted"]
for stage in ("direct", "stock", "bad-san", "direct-injection", "no-gateway", "outage", "vip-down"):
    target = triple(read(stage + "-inspect"))
    if stage not in ("outage", "vip-down"):
        assert not target["available_instances"]
    if stage in ("direct", "stock"):
        expected = "PERMISSION_DENIED" if stage == "direct" else "UNAVAILABLE"
        assert set(target["metadata_failure_statuses"].values()) == {expected}
    for method in ["echo", "async", "stream"] if stage == "outage" else ["echo"]:
        r = read(stage + "-" + method)
        assert not r["values"] and r["errors"] == {"UNAVAILABLE": r["calls"]} and r["status"] == "RPC_ERROR"
cleanup = read("cleanup")
assert len(cleanup) == 2
for ns, s in cleanup.items():
    assert s["observed"] == "NotFound" and state["uids"]["-/Namespace/" + ns] == s["uid"]
print(json.dumps(summary, indent=2))
