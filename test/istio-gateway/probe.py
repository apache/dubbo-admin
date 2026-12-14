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

"""Two isolated namespace roles, real Istio gateway, Dubbo Triple and Nacos."""

import argparse
import hashlib
import json
import subprocess
import time
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
ADMIN = HERE.parents[1]
IMAGE = "sca-registry.cn-hangzhou.cr.aliyuncs.com/dubbo/dubbo-xds-test@sha256:dd07aa3e16266a665524711429b0206361dbe0dead12619ecbef6cd79ee8a5cc"
OWNER = "dubbo.apache.org/gateway-probe"


def run(cmd, data=None, timeout=90):
    result = subprocess.run(cmd, input=data, capture_output=True, check=False, timeout=timeout)
    if result.returncode:
        raise RuntimeError(result.stderr.decode()[:600] or "command failed")
    return result.stdout


def obj(kind, name, ns=None, spec=None, labels=None, version="v1"):
    meta = dict(name=name, labels=labels or {})
    if ns:
        meta["namespace"] = ns
    result = dict(apiVersion=version, kind=kind, metadata=meta)
    if spec is not None:
        result["spec"] = spec
    return result


def save():
    temp = out / "state.tmp"
    temp.write_text(json.dumps(state, indent=2) + "\n")
    temp.replace(out / "state.json")


def kube(*args, data=None, timeout=60):
    return run(k + list(args), data=data, timeout=timeout)


def create(resources):
    for r in resources:
        r["metadata"]["labels"] = {**r["metadata"].get("labels", {}), OWNER: state["id"]}
    result = (
        kube(
            "create",
            "-f",
            "-",
            "-o",
            "json",
            data=json.dumps(dict(apiVersion="v1", kind="List", items=resources)).encode(),
        )
        .decode()
        .strip()
    )
    while result:
        r, end = json.JSONDecoder().raw_decode(result)
        result = result[end:].strip()
        m = r["metadata"]
        if m["labels"][OWNER] != state["id"]:
            raise ValueError("Unexpected owner")
        state["uids"][key(r["kind"], m["name"], m.get("namespace"))] = m["uid"]
        save()


def key(kind, name, ns=None):
    return "/".join([ns or "-", kind, name])


def check(r):
    m = r["metadata"]
    if (
        m["uid"] != state["uids"].get(key(r["kind"], m["name"], m.get("namespace")))
        or m["labels"].get(OWNER) != state["id"]
    ):
        raise ValueError("Resource owner or UID changed")
    return r


def get(ns, kind, name):
    return check(json.loads(kube("-n", ns, "get", kind, name, "-o", "json")))


def execute(ns, name, *cmd, data=None, container="app", timeout=60):
    get(ns, "pod", name)
    return kube(
        "-n",
        ns,
        "exec",
        *(["-i"] if data is not None else []),
        name,
        "-c",
        container,
        "--",
        *cmd,
        data=data,
        timeout=timeout,
    )


def start():
    for ns in [a, b]:
        if key("Namespace", ns) not in state["uids"]:
            create([obj("Namespace", ns, labels={"istio-injection": "enabled"})])
    for ns in [a, b]:
        print("Creating fixtures in", ns, flush=True)
        roles = ["consumer"] if ns == a else ["provider", "bridge"]
        objects = [obj("ServiceAccount", role, ns) for role in roles]
        if ns == b:
            objects += [
                obj(
                    "Service",
                    "echo",
                    b,
                    dict(
                        selector=dict(app="echo"),
                        ports=[dict(name="grpc-triple", port=7070, targetPort=17070)],
                    ),
                ),
                obj(
                    "PeerAuthentication",
                    "echo",
                    b,
                    dict(selector=dict(matchLabels=dict(app="echo")), mtls=dict(mode="STRICT")),
                    version="security.istio.io/v1",
                ),
                obj(
                    "AuthorizationPolicy",
                    "echo",
                    b,
                    dict(
                        selector=dict(matchLabels=dict(app="echo")),
                        action="ALLOW",
                        rules=[
                            {
                                "from": [
                                    dict(source=dict(principals=["cluster.local/ns/" + a + "/sa/consumer"]))
                                ],
                                "to": [dict(operation=dict(ports=["17070"]))],
                            }
                        ],
                    ),
                    version="security.istio.io/v1",
                ),
                obj(
                    "NetworkPolicy",
                    "echo",
                    b,
                    dict(
                        podSelector=dict(matchLabels=dict(app="echo")),
                        policyTypes=["Ingress"],
                        ingress=[
                            {
                                "from": [dict(podSelector=dict(matchLabels=dict(app="bridge")))],
                                "ports": [dict(port=17070)],
                            }
                        ],
                    ),
                    version="networking.k8s.io/v1",
                ),
                obj(
                    "Service",
                    "bridge",
                    b,
                    dict(
                        selector=dict(app="bridge"),
                        ports=[dict(name="tls-triple", port=15443, targetPort=15443)],
                    ),
                ),
            ]
            gateway = pod(
                b,
                "bridge",
                "bridge",
                dict(app="bridge", istio="bridge"),
                "gateway",
                dict(name="istio-proxy", image="auto", ports=[dict(containerPort=15443)]),
            )
            objects.append(gateway)
        for name in ["client"] if ns == a else ["v1", "v2"]:
            labels = dict(app="client") if ns == a else dict(app="echo", version=name)
            app = dict(
                name="app",
                image=IMAGE,
                command=["sh", "-c", "sleep 3500"],
                env=[dict(name="JAVA_TOOL_OPTIONS", value="-XX:ActiveProcessorCount=2 -Xmx400m")],
                resources=dict(requests=dict(cpu="200m", memory="384Mi"), limits=dict(cpu="1", memory="1Gi")),
            )
            objects.append(pod(ns, name, roles[0], labels, "grpc-agent", app))
        create(objects)


def pod(ns, name, sa, labels, template, container):
    p = obj(
        "Pod",
        name,
        ns,
        dict(
            serviceAccountName=sa, restartPolicy="Never", activeDeadlineSeconds=3600, containers=[container]
        ),
        labels,
    )
    p["metadata"]["annotations"] = {
        "inject.istio.io/templates": template,
        "proxy.istio.io/config": json.dumps(dict(holdApplicationUntilProxyStarts=True)),
    }
    return p


def main():
    global state, k, out, a, b
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["init", *actions])
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--kubeconfig", required=True)
    parser.add_argument("--expected-server", required=True)
    args = parser.parse_args()
    k = ["kubectl", "--kubeconfig", args.kubeconfig, "--request-timeout=35s"]
    if (
        kube("config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}").decode()
        != args.expected_server
    ):
        raise ValueError("unexpected server")
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    if args.action == "init":
        state = dict(id=uuid.uuid4().hex[:12], uids={})
        with (out / "state.json").open("x") as f:
            json.dump(state, f)
    else:
        state = json.loads((out / "state.json").read_text())
    a, b = ["dg-" + state["id"] + "-" + s for s in ("a", "b")]
    if args.action == "init":
        state["version"] = json.loads(kube("version", "-o", "json"))
        cp = json.loads(kube("-n", "istio-system", "get", "pods", "-l", "app=istiod", "-o", "json"))
        state["istiod"] = [
            dict(uid=p["metadata"]["uid"], images=[c["imageID"] for c in p["status"]["containerStatuses"]])
            for p in cp["items"]
        ]
        start()
    else:
        actions[args.action]()


def nacos():
    fixture = pod(
        b,
        "nacos",
        "default",
        dict(app="nacos"),
        "sidecar",
        dict(
            name="nacos",
            image="nacos/nacos-server:v2.5.2",
            env=[
                dict(name=k, value=v)
                for k, v in dict(MODE="standalone", JVM_XMS="256m", JVM_XMX="384m", JVM_XMN="96m").items()
            ],
            resources=dict(requests=dict(cpu="250m", memory="512Mi"), limits=dict(cpu="1", memory="1Gi")),
        ),
    )
    fixture["metadata"]["labels"]["sidecar.istio.io/inject"] = "false"
    fixture["metadata"].pop("annotations")
    fixture["spec"]["automountServiceAccountToken"] = False
    create([fixture])


def wait_ready():
    for ns in (a, b):
        check(json.loads(kube("get", "namespace", ns, "-o", "json")))
        kube(
            "-n",
            ns,
            "wait",
            "--for=condition=Ready",
            "pod",
            "-l",
            OWNER + "=" + state["id"],
            "--timeout=180s",
            "--request-timeout=190s",
            timeout=200,
        )
    execute(
        b,
        "nacos",
        "sh",
        "-ec",
        "for i in $(seq 1 80); do curl -fsS http://localhost:8848/nacos/v1/console/health/readiness && exit 0; sleep 1; done; exit 1",
        container="nacos",
        timeout=100,
    )


def providers():
    for name in ("v1", "v2"):
        execute(
            b,
            name,
            "sh",
            "-ec",
            "mkdir -p /tmp/run\ncd /tmp/run\ntest ! -f pid\n"
            'java -jar /opt/dubbo-xds/dubbo-xds-native-test-app-*.jar provider "$1" /tmp/run </dev/null > app.log 2>&1 & echo $! > pid',
            "provider",
            name,
        )
        print("Launched provider", name, flush=True)


def ips():
    listing = json.loads(kube("-n", b, "get", "pods", "-o", "json"))
    state["ips"] = {}
    state["images"] = {}
    for p in listing["items"] + [get(a, "pod", "client")]:
        name = check(p)["metadata"]["name"]
        state["ips"][name] = p["status"]["podIP"]
        state["images"][name] = [c["imageID"] for c in p["status"]["containerStatuses"]]
    save()


def replace_spec(kind, name, ns, spec):
    r = get(ns, kind, name)
    op = [
        dict(op="test", path="/metadata/" + field, value=r["metadata"][field])
        for field in ("uid", "resourceVersion")
    ]
    op.append(dict(op="replace", path="/spec", value=spec))
    return check(
        json.loads(kube("-n", ns, "patch", kind, name, "--type=json", "-p", json.dumps(op), "-o", "json"))
    )


def register(method):
    url = "http://localhost:8848/nacos/v1/ns/instance"
    query = "serviceName=echo-import&ip=" + state["ips"]["v2"] + "&port=17070&ephemeral=false"
    result = execute(b, "nacos", "curl", "-fsS", "-X", method, url + "?" + query, container="nacos")
    if result.strip() != b"ok":
        raise RuntimeError("Nacos change failed")


def prepare():
    ips()
    for name in ("v1", "v2"):
        execute(
            b,
            name,
            "sh",
            "-ec",
            "for i in $(seq 1 30); do test ! -f /tmp/run/provider-ready || exit 0; sleep 1; done; exit 1",
        )
    register("POST")
    allow = dict(
        selector=dict(matchLabels=dict(app="echo")),
        action="ALLOW",
        rules=[
            {
                "from": [
                    dict(
                        source=dict(
                            principals=["cluster.local/ns/" + a + "/sa/consumer"],
                            ipBlocks=[state["ips"]["bridge"] + "/32"],
                        )
                    )
                ],
                "to": [dict(operation=dict(ports=["17070"]))],
            }
        ],
    )
    replace_spec("authorizationpolicy", "echo", b, allow)
    print("Provider policy requires the original caller and the gateway socket IP", flush=True)


def render(stage):
    slices = json.loads(
        kube("-n", b, "get", "endpointslices", "-l", "kubernetes.io/service-name=echo", "-o", "json")
    )["items"]
    ready = {
        e["targetRef"]["uid"]: e["addresses"][0]
        for s in slices
        if any(p["port"] == 17070 for p in s["ports"])
        for e in s["endpoints"]
        if e["conditions"].get("ready") and e["targetRef"]["kind"] == "Pod"
    }
    nac = json.loads(
        execute(
            b,
            "nacos",
            "curl",
            "-fsS",
            "http://localhost:8848/nacos/v1/ns/instance/list?serviceName=echo-import",
            container="nacos",
        )
    )
    healthy = [i["ip"] for i in nac["hosts"] if i["healthy"] and i["enabled"] and i["port"] == 17070]
    providers = []
    for name in ["v1", "v2"]:
        p = get(b, "pod", name)
        uid = p["metadata"]["uid"]
        ip = p["status"]["podIP"]
        if (
            p["spec"]["serviceAccountName"] != "provider"
            or p["metadata"]["labels"]["version"] != name
            or ip != state["ips"][name]
        ):
            raise ValueError("Invalid provider")
        if (name == "v1" and ready.get(uid) == ip) or (name == "v2" and ip in healthy):
            providers.append(dict(UID=uid, IP=ip, Port=17070))
    for p in providers:
        p["Weight"] = 100 // len(providers)
    binding = dict(
        Name="echo",
        Consumer=a,
        Provider=b,
        Account="provider",
        GatewayIP=state["ips"]["bridge"],
        ServicePort=7070,
        GatewayPort=15443,
        Providers=providers,
    )
    (out / (stage + "-sources.json")).write_text(
        json.dumps(dict(ready=ready, nacos=healthy, binding=binding), indent=2)
    )
    print("Eligible providers", len(providers), flush=True)
    objects = json.loads(
        run(
            ["go", "-C", str(ADMIN), "run", "./test/istio-gateway"], json.dumps(binding).encode(), timeout=180
        )
    )
    (out / (stage + "-objects.json")).write_text(json.dumps(objects, indent=2))
    return objects


def install():
    objects = render("initial")
    if len(objects) != 10:
        raise RuntimeError("need both providers")
    create(objects)


def launch(mode="gateway"):
    host = "echo." + b + ".dubbo.mesh"
    props = []
    if mode == "direct":
        host = "echo." + b + ".svc.cluster.local"
        if not state["uids"].get(key("DestinationRule", "direct", a)):
            create(
                [
                    obj(
                        "DestinationRule",
                        "direct",
                        a,
                        dict(host=host, exportTo=["."], trafficPolicy=dict(tls=dict(mode="ISTIO_MUTUAL"))),
                        version="networking.istio.io/v1",
                    )
                ]
            )
    if mode == "gateway":
        adapter = (ADMIN.parent / "dubbo/dubbo-test/xds/target/adapter.jar").read_bytes()
        state["adapter"] = hashlib.sha256(adapter).hexdigest()
        save()
        execute(a, "client", "sh", "-ec", "cat > /tmp/adapter.jar", data=adapter)
        props = [
            "-Ddubbo.xds.gateway.host=" + host,
            "-Ddubbo.xds.gateway.address=" + state.get("vip", state["ips"]["bridge"]) + ":15443",
            "-Ddubbo.xds.gateway.identity=spiffe://cluster.local/ns/" + b + "/sa/provider",
        ]
    cp = ("/tmp/adapter.jar:" if props else "") + "/opt/dubbo-xds/*:/opt/dubbo-xds/lib/*"
    print(
        execute(
            a,
            "client",
            "sh",
            "-ec",
            'd=/tmp/$1\nshift\nmkdir -p "$d"\ncd "$d"\ntest ! -f pid\n'
            'java -Ddubbo.application.qos-enable=false "$@" "$d" </dev/null >app.log 2>&1 & echo $! >pid\ncat pid',
            "consumer",
            mode,
            "-cp",
            cp,
            *props,
            "org.apache.dubbo.xds.test.NativeXdsApplication",
            "consumer",
            host,
        ).decode()
    )


def stop(mode):
    execute(
        a,
        "client",
        "sh",
        "-ec",
        'cd "/tmp/$1"\np=$(cat pid)\ngrep -aq NativeXdsApplication /proc/$p/cmdline\nkill "$p"\nmv pid oldpid',
        "stop",
        mode,
    )


def request(stage, mode="gateway", tests=(("inspect", 1),)):
    code = """
cd /tmp/$1
shift
for i in $(seq 1 50); do test ! -f consumer-ready || break; sleep .2; done
test -f consumer-ready
cd commands
while test $# -gt 0; do
  id=$1
  printf '%s\\n' "$2" > "$id.tmp"
  mv "$id.tmp" "$id.request"
  for i in $(seq 1 200); do test ! -f "$id.json" || break; sleep .1; done
  cat "$id.json"
  echo
  shift 2
done
"""
    args = []
    for method, count in tests:
        args.extend(
            [
                uuid.uuid4().hex,
                "method=" + method + "\ncount=" + str(count) + "\nmessage=bridge\ntimeout=1800\nprotocol=tri",
            ]
        )
    results = execute(a, "client", "sh", "-ec", code, "request", mode, *args).decode().strip()
    ret = {}
    for method, count in tests:
        r, end = json.JSONDecoder().raw_decode(results)
        results = results[end:].strip()
        (out / (stage + "-" + method + ".json")).write_text(json.dumps(r, indent=2))
        ret[method] = r
        if method != "inspect":
            print(
                method,
                r["status"],
                {v: sum(s.startswith(v) for s in r["values"]) for v in ("v1", "v2")},
                r["errors"],
            )
    return ret


def baseline(mode):
    result = request(mode, mode, [("inspect", 1), ("echo", 2)])
    stop(mode)
    t = target(result["inspect"])
    expected = "PERMISSION_DENIED" if mode == "direct" else "UNAVAILABLE"
    if (
        result["echo"]["values"]
        or result["echo"]["status"] != "RPC_ERROR"
        or t["available_instances"]
        or t["discovered_endpoints"] != 2
        or set(t["metadata_failure_statuses"].values()) != {expected}
    ):
        raise RuntimeError("unexpected control result")


def verify(stage="mixed", versions=("v1", "v2"), count=40):
    r = request(stage, tests=[("inspect", 1), ("echo", count), ("async", 20), ("stream", 10)])
    checktarget(r["inspect"], len(versions))
    for method in ["echo", "async", "stream"]:
        t = r[method]
        want = t["calls"] * (3 if method == "stream" else 1)
        if (
            t["status"] != "OK"
            or len(t["values"]) != want
            or any(v.split(":")[0] not in versions for v in t["values"])
        ):
            raise ValueError("unexpected results: " + method)
    if set(versions) != {v.split(":")[0] for v in r["echo"]["values"]}:
        raise ValueError("expected all versions")


def target(r):
    return next(t for k, t in r["targets"].items() if k.startswith("tri://"))


def checktarget(r, n):
    t = target(r)
    if t["available_instances"] != n or len({i["cluster"] for i in t["instances"]}) != n:
        raise ValueError("wrong gateway instance count")
    if any(
        i["host"] != state.get("vip", state["ips"]["bridge"]) or i["workload_port"] != 15443
        for i in t["instances"]
    ):
        raise ValueError("unexpected direct address")


def switch(on):
    stage = "restored" if on else "withdrawn"
    register("POST" if on else "DELETE")
    objects = render(stage)
    if len(objects) != (10 if on else 7):
        raise ValueError("unexpected Nacos snapshot")
    initial = json.loads((out / "initial-objects.json").read_text())
    v2 = next(
        o
        for o in initial
        if o["kind"] == "ServiceEntry"
        and o["metadata"]["namespace"] == b
        and o["spec"]["endpoints"][0]["address"] == state["ips"]["v2"]
    )

    def backend():
        if not on:
            v2["spec"]["endpoints"] = []
        replace_spec("serviceentry", v2["metadata"]["name"], b, v2["spec"])

    dr, vs = objects[-2:]
    if on:
        backend()
        replace_spec("destinationrule", "echo", a, dr["spec"])
        replace_spec("virtualservice", "echo", a, vs["spec"])
    else:
        replace_spec("virtualservice", "echo", a, vs["spec"])
        replace_spec("destinationrule", "echo", a, dr["spec"])
        backend()
    time.sleep(4)
    verify(stage, ("v1", "v2") if on else ("v1",))


def consumer_entry():
    return json.loads((out / "initial-objects.json").read_text())[-3]["spec"]


def negative(stage):
    spec = consumer_entry()
    if stage == "bad-san":
        spec["subjectAltNames"] = ["spiffe://cluster.local/ns/" + b + "/sa/bridge"]
    elif stage == "no-gateway":
        spec["endpoints"] = []
    elif stage == "direct-injection":
        spec["endpoints"] = [dict(address=state["ips"]["v1"], ports={"grpc-triple": 17070})]
    else:
        raise ValueError(stage)
    replace_spec("serviceentry", "echo", a, spec)
    try:
        time.sleep(5)
        r = request(stage, tests=[("inspect", 1), ("echo", 2)])
        t = target(r["inspect"])
        print("Discovered", t["discovered_endpoints"], "available", t["available_instances"])
        if r["echo"]["status"] != "RPC_ERROR" or r["echo"]["values"] or t["available_instances"]:
            raise RuntimeError("invalid gateway was usable")
    finally:
        replace_spec("serviceentry", "echo", a, consumer_entry())
    time.sleep(5)
    verify(stage + "-recovery")


def record():
    hashes = {}
    for ns, name in [(a, "client"), (b, "v1"), (b, "v2")]:
        report = execute(
            ns,
            name,
            "sh",
            "-ec",
            "java -version 2>&1 | grep version | head -1\ncd /opt/dubbo-xds\nsha256sum *.jar lib/*.jar\nif test -e /tmp/adapter.jar; then sha256sum /tmp/adapter.jar; fi",
        ).decode()
        hashes[name] = report.splitlines()
    (out / "runtime.json").write_text(json.dumps(hashes, indent=2))
    if not hashes["v1"] == hashes["v2"] == hashes["client"][:-1] or not hashes["client"][-1].startswith(
        state["adapter"]
    ):
        raise RuntimeError("hash mismatch")
    print(hashes["v1"][0], len(hashes["v1"]) - 1, "baseline artifacts")
    result = execute(
        b,
        "bridge",
        "pilot-agent",
        "request",
        "GET",
        "config_dump?resource=dynamic_listeners",
        container="istio-proxy",
    )
    lines = [line.strip() for line in result.decode().splitlines() if "p17070-" in line or "15443" in line]
    (out / "gateway-listeners.txt").write_text("\n".join(lines) + "\n")


def separate():
    svc = get(b, "service", "echo")["spec"]
    svc["selector"]["version"] = "v1"
    replace_spec("service", "echo", b, svc)
    time.sleep(5)
    resources = render("separate")
    sources = json.loads((out / "separate-sources.json").read_text())
    if len(sources["ready"]) != 1 or len(resources) != 10 or sources["nacos"] != [state["ips"]["v2"]]:
        raise RuntimeError("memberships not disjoint")
    verify("separate")


def cold():
    execute(
        b,
        "v2",
        "sh",
        "-ec",
        'cd /tmp/run\np=$(cat pid)\ngrep -aq dubbo-xds-native-test-app /proc/$p/cmdline\nkill "$p"\n'
        "for i in $(seq 1 120); do test -s /proc/$p/cmdline || test -f /proc/$p/cmdline || break; "
        "grep -aq dubbo-xds-native-test-app /proc/$p/cmdline || break; sleep .1; done\n"
        "mkdir /tmp/cold\ncd /tmp/cold\n"
        "java -jar /opt/dubbo-xds/dubbo-xds-native-test-app-*.jar provider v2 /tmp/cold </dev/null >app.log 2>&1 & echo $! >pid",
    )
    stop("gateway")
    launch()
    time.sleep(18)
    execute(b, "v2", "test", "-f", "/tmp/cold/provider-ready")
    verify("cold")


def outage():
    ns = b
    pod = get(ns, "pod", "bridge")
    path = "/api/v1/namespaces/" + ns + "/pods/bridge"
    uid = pod["metadata"]["uid"]
    opts = dict(apiVersion="v1", kind="DeleteOptions", preconditions=dict(uid=uid), gracePeriodSeconds=5)
    kube("delete", "--raw", path, "-f", "-", data=json.dumps(opts).encode())
    waitgone("pod", "bridge", ns)
    live = [get(b, "pod", v) for v in ("v1", "v2")]
    execute(b, "v1", "sh", "-ec", "grep -aq dubbo-xds-native /proc/$(cat /tmp/run/pid)/cmdline")
    execute(b, "v2", "sh", "-ec", "grep -aq dubbo-xds-native /proc/$(cat /tmp/cold/pid)/cmdline")
    status = dict(gateway=uid, deleted=True, providers=[check(p)["metadata"]["uid"] for p in live])
    (out / "outage.json").write_text(json.dumps(status, indent=2))
    r = request("outage", tests=[("inspect", 1), ("echo", 2), ("async", 1), ("stream", 1)])
    for method in ("echo", "async", "stream"):
        if r[method]["values"] or r[method]["status"] != "RPC_ERROR":
            raise RuntimeError("gateway bypassed")


def waitgone(kind, name, ns):
    for i in range(25):
        if not kube("-n", ns, "get", kind, name, "--ignore-not-found", "-o", "name").strip():
            return
        time.sleep(2)
    raise RuntimeError("still present: " + name)


def cleanup():
    report = {}
    for ns in (a, b):
        uid = state["uids"].get(key("Namespace", ns))
        if not uid:
            continue
        path = "/api/v1/namespaces/" + ns
        current = kube("get", "namespace", ns, "--ignore-not-found", "-o", "json").strip()
        if current:
            check(json.loads(current))
            opts = dict(apiVersion="v1", kind="DeleteOptions", preconditions=dict(uid=uid))
            kube("delete", "--raw", path, "-f", "-", data=json.dumps(opts).encode())
        report[ns] = dict(uid=uid)
    for ns in report:
        waitgone("namespace", ns, ns)
        report[ns]["observed"] = "NotFound"
        print(ns, "NotFound")
        (out / "cleanup.json").write_text(json.dumps(report, indent=2))


def newbridge(name, previous=None):
    create(
        [
            pod(
                b,
                name,
                "bridge",
                dict(app="bridge", istio="bridge"),
                "gateway",
                dict(name="istio-proxy", image="auto", ports=[dict(containerPort=15443)]),
            )
        ]
    )
    kube(
        "-n",
        b,
        "wait",
        "--for=condition=Ready",
        "pod/" + name,
        "--timeout=120s",
        "--request-timeout=130s",
        timeout=140,
    )
    p = get(b, "pod", name)
    state["ips"][name] = p["status"]["podIP"]
    state["images"][name] = [c["imageID"] for c in p["status"]["containerStatuses"]]
    save()
    allow_bridges([name, previous] if previous else [name])


def allow_bridges(names):
    allow = get(b, "authorizationpolicy", "echo")["spec"]
    allow["rules"][0]["from"][0]["source"]["ipBlocks"] = [state["ips"][name] + "/32" for name in names]
    replace_spec("authorizationpolicy", "echo", b, allow)


def vip():
    newbridge("bridge2")
    state["vip"] = get(b, "service", "bridge")["spec"]["clusterIP"]
    save()
    spec = consumer_entry()
    spec["endpoints"][0]["address"] = state["vip"]
    replace_spec("serviceentry", "echo", a, spec)
    stop("gateway")
    launch()
    time.sleep(23)
    verify("vip")


def replace():
    p = get(b, "pod", "bridge2")
    opts = dict(
        apiVersion="v1",
        kind="DeleteOptions",
        preconditions=dict(uid=p["metadata"]["uid"]),
        gracePeriodSeconds=5,
    )
    kube(
        "delete",
        "--raw",
        "/api/v1/namespaces/" + b + "/pods/bridge2",
        "-f",
        "-",
        data=json.dumps(opts).encode(),
    )
    waitgone("pod", "bridge2", b)
    r = request("vip-down", tests=[("inspect", 1), ("echo", 2)])
    if r["echo"]["values"] or r["echo"]["status"] != "RPC_ERROR":
        raise RuntimeError("unexpected success without gateway")
    newbridge("bridge3")
    time.sleep(15)
    verify("vip-recovered")


def roll():
    newbridge("bridge4", "bridge3")
    if state["ips"]["bridge4"] == state["ips"]["bridge3"]:
        raise RuntimeError("expected different gateway addresses")
    time.sleep(4)
    old = get(b, "pod", "bridge3")
    opts = dict(
        apiVersion="v1",
        kind="DeleteOptions",
        preconditions=dict(uid=old["metadata"]["uid"]),
        gracePeriodSeconds=5,
    )
    kube(
        "delete",
        "--raw",
        "/api/v1/namespaces/" + b + "/pods/bridge3",
        "-f",
        "-",
        data=json.dumps(opts).encode(),
    )
    waitgone("pod", "bridge3", b)
    allow_bridges(["bridge4"])
    slices = json.loads(
        kube("-n", b, "get", "endpointslices", "-l", "kubernetes.io/service-name=bridge", "-o", "json")
    )["items"]
    ready = [e["addresses"][0] for s in slices for e in s["endpoints"] if e["conditions"].get("ready")]
    if ready != [state["ips"]["bridge4"]]:
        raise RuntimeError(ready)
    (out / "roll.json").write_text(
        json.dumps(dict(vip=state["vip"], old=state["ips"]["bridge3"], ready=ready))
    )
    verify("roll")


actions = {
    "roll": roll,
    "vip": vip,
    "replace": replace,
    "outage": outage,
    "cleanup": cleanup,
    "cold": cold,
    "separate": separate,
    "badsan": lambda: negative("bad-san"),
    "empty": lambda: negative("no-gateway"),
    "inject": lambda: negative("direct-injection"),
    "record": record,
    "withdraw": lambda: switch(False),
    "restore": lambda: switch(True),
    "mixed": verify,
    "checkdirect": lambda: baseline("direct"),
    "checkstock": lambda: baseline("stock"),
    "stop": lambda: stop("gateway"),
    "launch": launch,
    "direct": lambda: launch("direct"),
    "stock": lambda: launch("stock"),
    "install": install,
    "prepare": prepare,
    "nacos": nacos,
    "wait": wait_ready,
    "providers": providers,
}
if __name__ == "__main__":
    main()
