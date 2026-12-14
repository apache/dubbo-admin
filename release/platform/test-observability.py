# Licensed to the Apache Software Foundation (ASF) under one or more
# contributor license agreements. See the NOTICE file distributed with
# this work for additional information regarding copyright ownership.
# The ASF licenses this file to You under the Apache License, Version 2.0
# (the "License"); you may not use this file except in compliance with
# the License. You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Smoke-test the chart's provisioning files on a disposable internal Docker network."""

import os
from pathlib import Path
import secrets
import subprocess
import tempfile

import yaml


def docker(*args, **kwargs):
    return subprocess.check_output(["docker", *args], text=True, **kwargs).strip()


def test():
    chart = Path(__file__).resolve().parents[2] / "charts/dubbo-admin"
    config = subprocess.check_output(["helm", "template", "dubbo-admin", str(chart),
                                      "-n", "dubbo-system", "--set", "profile=demo"])
    objects = {(obj["kind"], obj["metadata"]["name"]): obj
               for obj in yaml.safe_load_all(config) if obj}
    network = "dubbo-check-" + secrets.token_hex(5)
    containers = []
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        for name in ("prometheus", "grafana", "dashboards"):
            for file, data in objects["ConfigMap", "dubbo-" + name]["data"].items():
                dest = root / name / file
                dest.parent.mkdir(exist_ok=True)
                dest.write_text(data)

        def start(name, *args):
            key = "dubbo-" + name
            app = objects["Deployment", key]["spec"]["template"]["spec"]["containers"][0]
            containers.append(docker("run", "-d", "--rm", "--network", network, "--pull=never",
                                     "--network-alias", key + ".dubbo-system.svc", *args, app["image"]))

        prom = objects["Deployment", "dubbo-prometheus"]["spec"]["template"]["spec"]["containers"][0]
        print(docker("run", "--network", "none", "--rm", "--pull=never", "--entrypoint", "promtool",
                     "-v", f"{root}/prometheus:/check:ro", prom["image"], "check", "config",
                     "--syntax-only", "/check/prometheus.yml"))
        docker("network", "create", "--internal", network)
        try:
            # The Kubernetes API is unavailable here. Use the stock self-scrape for the datasource probe.
            start("prometheus")
            start("jaeger")
            os.environ["GF_SECURITY_ADMIN_PASSWORD"] = secrets.token_hex(18)
            start("grafana", "-e", "GF_SECURITY_ADMIN_PASSWORD", "-e", "GF_PLUGINS_PREINSTALL_DISABLED=true",
                  "-v", f"{root}/grafana/sources.yaml:/etc/grafana/provisioning/datasources/sources.yaml:ro",
                  "-v", f"{root}/grafana/dashboards.yaml:/etc/grafana/provisioning/dashboards/dashboards.yaml:ro",
                  "-v", f"{root}/dashboards:/etc/dubbo/dashboards:ro")
            print(docker("run", "--rm", "--network", network, "--pull=never", "-i", "-e",
                         "GF_SECURITY_ADMIN_PASSWORD", "python:3.12-slim-bookworm", "python", "-",
                         input=PROBE, timeout=100))
        finally:
            for container in reversed(containers):
                subprocess.run(["docker", "rm", "-f", container], stdout=subprocess.DEVNULL, check=False)
            docker("network", "rm", network)


PROBE = """
import base64, json, os, time, urllib.request

grafana = 'http://dubbo-grafana.dubbo-system.svc:3000'
jaeger = 'http://dubbo-jaeger.dubbo-system.svc'
auth = 'Basic ' + base64.b64encode(('admin:' + os.environ['GF_SECURITY_ADMIN_PASSWORD']).encode()).decode()

def call(url, body=None):
    headers = {'Content-Type': 'application/json'}
    if url.startswith(grafana + '/'):
        headers['Authorization'] = auth
    req = urllib.request.Request(url, None if body is None else json.dumps(body).encode(), headers)
    with urllib.request.urlopen(req, timeout=3) as res:
        return json.loads(res.read() or '{}')

def wait_for(check):
    for _ in range(50):
        try:
            if check():
                return
        except (OSError, ValueError):
            pass
        time.sleep(0.5)
    raise RuntimeError('probe timed out at line %s' % check.__code__.co_firstlineno)

wait_for(lambda: len(call(grafana + '/api/search?type=dash-db')) == 7)
assert {d['uid'] for d in call(grafana + '/api/datasources')} == {'dubbo-prometheus', 'dubbo-jaeger'}
wait_for(lambda: call(grafana + '/api/datasources/proxy/uid/dubbo-prometheus/api/v1/query?query=vector(1)')['status'] == 'success')
now = time.time_ns()
span = dict(traceId='0123456789abcdef0123456789abcdef',spanId='0123456789abcdef',
            name='reserve',kind=2,startTimeUnixNano=str(now-1000000),endTimeUnixNano=str(now))
payload = {'resourceSpans':[{'resource':{'attributes':[{'key':'service.name','value':{'stringValue':'dubbo-smoke'}}]},
                              'scopeSpans':[{'spans':[span]}]}]}
call(jaeger + ':4318/v1/traces', payload)
wait_for(lambda: 'dubbo-smoke' in call(grafana + '/api/datasources/proxy/uid/dubbo-jaeger/api/services')['data'])
print('7 dashboards, PromQL via Grafana and OTLP to Jaeger via Grafana query passed')
"""


if __name__ == "__main__":
    test()
