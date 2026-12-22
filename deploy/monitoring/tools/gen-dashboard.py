#!/usr/bin/env python3
"""Writes deploy/monitoring/manifests/dashboard-slos.yaml (a ConfigMap Grafana's
sidecar loads). Edit here, then run: python3 deploy/monitoring/tools/gen-dashboard.py"""
import json, pathlib

P = {"type": "prometheus", "uid": "prometheus"}
L = {"type": "loki", "uid": "loki"}
REAL = 'route!~"/healthz|/readyz|/mcp"'  # as in gen-slo-rules.py
panels, y = [], 0

def add(p, w, h):
    global y
    x = sum(q["gridPos"]["w"] for q in panels if q["gridPos"]["y"] == y)
    if x + w > 24:
        y += max(q["gridPos"]["h"] for q in panels if q["gridPos"]["y"] == y); x = 0
    p["gridPos"] = {"x": x, "y": y, "w": w, "h": h}; p["id"] = len(panels) + 1; panels.append(p)

def row(title):
    global y
    if panels: y = max(q["gridPos"]["y"] + q["gridPos"]["h"] for q in panels)
    add({"type": "row", "title": title, "collapsed": False, "panels": []}, 24, 1)
    y += 1

def stat(title, expr, unit, steps, desc=""):
    add({"type": "stat", "title": title, "description": desc, "datasource": P,
         "targets": [{"refId": "A", "expr": expr, "datasource": P}],
         "options": {"reduceOptions": {"calcs": ["lastNotNull"]}, "colorMode": "background", "graphMode": "none"},
         "fieldConfig": {"defaults": {"unit": unit, "decimals": 2,
             "thresholds": {"mode": "absolute", "steps": steps}}, "overrides": []}}, 6, 4)

def ts(title, targets, unit, w=12, desc=""):
    add({"type": "timeseries", "title": title, "description": desc, "datasource": P,
         "targets": [{"refId": chr(65 + i), "expr": e, "legendFormat": l, "datasource": P} for i, (e, l) in enumerate(targets)],
         "fieldConfig": {"defaults": {"unit": unit}, "overrides": []}}, w, 8)

red_green = lambda t: [{"color": "red", "value": None}, {"color": "green", "value": t}]
for slo, objective, what in [("availability", 0.995, "synthetic checks of /readyz through the public address"),
                             ("latency", 0.95, "real requests under 300 ms")]:
    budget = round(1 - objective, 6)
    row(f"{slo.capitalize()} SLO: {objective:.1%} of {what}, 30 days")
    stat("SLI, last 30 days", f"1 - slo:plantracker_{slo}:error_ratio_rate30d", "percentunit", red_green(objective))
    stat("Error budget left", f"1 - slo:plantracker_{slo}:error_ratio_rate30d / {budget}", "percentunit",
         [{"color": "red", "value": None}, {"color": "orange", "value": 0}, {"color": "green", "value": 0.25}],
         "Share of the 30-day error budget not yet used. Below 0: SLO missed.")
    stat("Burn rate, 1 h", f"slo:plantracker_{slo}:error_ratio_rate1h / {budget}", "none",
         [{"color": "green", "value": None}, {"color": "orange", "value": 1}, {"color": "red", "value": 14.4}],
         "1 = spending the budget exactly over 30 days. 14.4 for an hour pages.")
    stat("Burn rate, 6 h", f"slo:plantracker_{slo}:error_ratio_rate6h / {budget}", "none",
         [{"color": "green", "value": None}, {"color": "orange", "value": 1}, {"color": "red", "value": 6}])
    ts("Burn rate by window", [(f"slo:plantracker_{slo}:error_ratio_rate{w} / {budget}", w) for w in ["5m", "1h", "6h", "1d"]],
       "none", 24, "Fast-burn page: 1h and 5m above 14.4, or 6h and 30m above 6.")

row("Traffic")
ts("Requests per second by route and code (app)",
   [(f'sum by (route, code) (rate(plantracker_http_requests_total{{{REAL}}}[5m]))', "{{code}} {{route}}")], "reqps")
ts("p95 latency by route (app)",
   [(f'histogram_quantile(0.95, sum by (le, route) (rate(plantracker_http_request_duration_seconds_bucket{{{REAL}}}[5m])))', "{{route}}")], "s")
ts("What clients got (Traefik)",
   [('sum by (code) (rate(traefik_service_requests_total{service=~"plan-tracker-plan-tracker-.*"}[5m]))', "{{code}}")], "reqps",
   desc="Includes 502/504 from Traefik when no app pod answered, which the app's own metrics can't see.")
ts("Synthetic check: duration and result",
   [('probe_duration_seconds{instance="https://plan.upenderbattu.com/readyz"}', "duration"),
    ('probe_success{instance="https://plan.upenderbattu.com/readyz"}', "success (1 = ok)")], "s")

row("Pods and database")
ts("App pods: memory vs limit", [('sum by (pod) (container_memory_working_set_bytes{namespace="plan-tracker", container="app"})', "{{pod}}"),
    ('max(kube_pod_container_resource_limits{namespace="plan-tracker", container="app", resource="memory"})', "limit")], "bytes")
ts("Restarts (last 1 h)", [('sum by (pod) (increase(kube_pod_container_status_restarts_total{namespace="plan-tracker"}[1h]))', "{{pod}}")], "none")
ts("Postgres: connections and WAL archiving",
   [('sum(cnpg_backends_total{namespace="plan-tracker"})', "connections"),
    ('cnpg_pg_stat_archiver_seconds_since_last_archival{namespace="plan-tracker"}', "seconds since last WAL archived")], "none")
ts("Disk used (node)", [('1 - node_filesystem_avail_bytes{mountpoint="/"} / node_filesystem_size_bytes{mountpoint="/"}', "/")], "percentunit")

row("Logs")
add({"type": "logs", "title": "App logs (Loki)", "datasource": L,
     "targets": [{"refId": "A", "datasource": L, "expr": '{namespace="plan-tracker", app="plan-tracker"} | json | level!="DEBUG"'}],
     "options": {"showTime": True, "wrapLogMessage": True, "sortOrder": "Descending"}}, 24, 10)

dash = {"title": "Plan tracker SLOs", "uid": "plan-tracker-slos", "tags": ["plan-tracker", "slo"],
        "timezone": "browser", "refresh": "1m", "time": {"from": "now-24h", "to": "now"},
        "schemaVersion": 39, "editable": True, "panels": panels}
body = json.dumps(dash, indent=1)
out = ["# GENERATED by deploy/monitoring/tools/gen-dashboard.py; do not edit by hand.",
       "apiVersion: v1", "kind: ConfigMap", "metadata:", "  name: dashboard-plan-tracker-slos",
       "  namespace: monitoring", "  labels:", '    grafana_dashboard: "1"', "data:",
       "  plan-tracker-slos.json: |"] + ["    " + l for l in body.splitlines()]
p = pathlib.Path(__file__).resolve().parents[1] / "manifests" / "dashboard-slos.yaml"
p.write_text("\n".join(out) + "\n"); print("wrote", p, len(panels), "panels")
