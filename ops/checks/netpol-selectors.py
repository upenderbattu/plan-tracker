"""Fail if a NetworkPolicy in the plan-tracker namespace selects no pods.

Drill 3 (docs/postmortems/2026-12-07-netpol.md): a NetworkPolicy that allowed
app=plan-tracker instead of the app's real label cut the app off from Postgres.
Running pods kept their open connections, so nothing failed until they restarted:
a latent outage. This check catches that class before deploy: every podSelector
(the policy's own, and every same-namespace peer) must match the labels of a pod
the repo creates: the Helm chart's workloads or the CloudNativePG cluster.

Run: python3 ops/checks/netpol-selectors.py   (needs helm and PyYAML)
"""
import pathlib
import subprocess
import sys

import yaml

ROOT = pathlib.Path(__file__).resolve().parents[2]
NS = "plan-tracker"
chart = subprocess.run(
    ["helm", "template", "plan-tracker", str(ROOT / "deploy/charts/plan-tracker"),
     "-f", str(ROOT / "deploy/charts/plan-tracker/values-prod.yaml"), "--namespace", NS],
    check=True, capture_output=True, text=True).stdout
docs = [d for d in yaml.safe_load_all(chart) if d]
for p in sorted((ROOT / "deploy/plan-tracker").glob("*.yaml")):
    docs += [d for d in yaml.safe_load_all(p.read_text()) if d]

pods = {}  # workload -> pod labels
for d in docs:
    kind, name = d.get("kind"), d.get("metadata", {}).get("name")
    if kind in ("Deployment", "StatefulSet", "DaemonSet", "Job"):
        pods[f"{kind}/{name}"] = d["spec"]["template"]["metadata"].get("labels", {})
    elif kind == "Cluster" and d.get("apiVersion", "").startswith("postgresql.cnpg.io"):
        pods[f"Cluster/{name}"] = {"cnpg.io/cluster": name}  # CloudNativePG labels its pods

def matches(sel):
    if sel.get("matchExpressions"):
        return ["(matchExpressions not checked)"]
    want = sel.get("matchLabels") or {}
    return [w for w, labels in pods.items() if all(labels.get(k) == v for k, v in want.items())]

errors, checked = [], 0
for d in docs:
    if d.get("kind") != "NetworkPolicy":
        continue
    name = d["metadata"]["name"]
    sels = [("spec.podSelector", d["spec"].get("podSelector", {}))]
    for direction, key in (("ingress", "from"), ("egress", "to")):
        for i, rule in enumerate(d["spec"].get(direction) or []):
            for j, peer in enumerate(rule.get(key) or []):
                if "podSelector" in peer and "namespaceSelector" not in peer:
                    sels.append((f"{direction}[{i}].{key}[{j}].podSelector", peer["podSelector"]))
    for where, sel in sels:
        checked += 1
        if sel and not matches(sel):
            errors.append(f"NetworkPolicy {name} {where} {sel} matches no pod "
                          f"(known pod labels: {pods})")
if errors:
    print("\n".join(errors))
    sys.exit(1)
print(f"ok: {checked} selectors in NetworkPolicies match pods ({', '.join(pods)})")
