# Takes screenshots of the Prometheus targets page and two Grafana dashboards.
import sys
from playwright.sync_api import sync_playwright

out = sys.argv[1]
with sync_playwright() as p:
    b = p.chromium.launch()
    pg = b.new_page(viewport={"width": 1440, "height": 900})
    pg.goto("http://localhost:9090/targets")
    pg.wait_for_timeout(5000)
    pg.screenshot(path=f"{out}/prometheus-targets.png", full_page=False)
    pg.goto("http://localhost:3000/login")
    pg.fill("input[name=user]", "admin")
    pg.fill("input[name=password]", "heimdall-demo")
    pg.click("button[type=submit]")
    pg.wait_for_timeout(3000)
    for query, name in (("Node Exporter / Nodes", "grafana-nodes"), ("etcd", "grafana-etcd"),
                        ("Kubernetes / Compute Resources / Cluster", "grafana-cluster")):
        r = pg.request.get("http://localhost:3000/api/search", params={"query": query})
        hits = [h for h in r.json() if h.get("type") == "dash-db"]
        if not hits:
            print("no dashboard for", query)
            continue
        pg.goto("http://localhost:3000" + hits[0]["url"] + "?from=now-30m&to=now&kiosk")
        pg.wait_for_timeout(12000)
        pg.screenshot(path=f"{out}/{name}.png")
        print("saved", name, hits[0]["title"])
    b.close()
