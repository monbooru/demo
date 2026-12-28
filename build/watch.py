#!/usr/bin/env python3
"""watch.py: check the live demo from outside and exit 1 with the reasons
when something needs a look, so the workflow's failure sends the mail."""
import json
import os
import socket
import subprocess
import ssl
import sys
import time
import urllib.request

problems = []
st = {}


def get(url):
    req = urllib.request.Request(url, headers={"User-Agent": "monbooru-demo-watch"})
    if url.startswith("https://api.github.com/") and os.environ.get("GH_TOKEN"):
        req.add_header("Authorization", f"Bearer {os.environ['GH_TOKEN']}")
    with urllib.request.urlopen(req, timeout=30) as r:
        return r.status, r.read()


def age(stamp):
    return time.time() - time.mktime(time.strptime(stamp, "%Y-%m-%dT%H:%M:%SZ"))


def days_left(host):
    ctx = ssl.create_default_context()
    with socket.create_connection((host, 443), timeout=30) as s, ctx.wrap_socket(s, server_hostname=host) as t:
        end = ssl.cert_time_to_seconds(t.getpeercert()["notAfter"])
    return (end - time.time()) / 86400


try:
    code, body = get("https://demo.monbooru.com/")
    if code != 200 or b"monbooru demo" not in body:
        problems.append(f"the start page answered {code} without its title")
except Exception as e:
    problems.append(f"the start page does not answer: {e}")
try:
    code, body = get("https://docs.monbooru.com/")
    if code != 200 or b"monbooru" not in body:
        problems.append(f"the docs answered {code} without their pages")
except Exception as e:
    problems.append(f"the docs do not answer: {e}")
for host in ("monbooru.com", "demo.monbooru.com", "docs.monbooru.com"):
    try:
        if (left := days_left(host)) < 14:
            problems.append(f"the certificate of {host} ends in {left:.0f} days")
    except Exception as e:
        problems.append(f"no certificate read from {host}: {e}")
try:
    st = json.loads(get("https://demo.monbooru.com/.demo/status.json")[1])
    if st["full_minutes"] >= 30:
        problems.append(f"the demo has been full for {st['full_minutes']} minutes")
    if st["traffic_today"] >= st["traffic_limit"]:
        problems.append("the day's traffic is used up, so the demo is closed until midnight UTC")
    tpl = st.get("template") or {}
    latest = json.loads(get("https://api.github.com/repos/monbooru/monbooru/releases/latest")[1])
    if tpl.get("monbooru") != latest["tag_name"] and age(latest["published_at"]) > 2 * 86400:
        problems.append(f"the demo runs monbooru {tpl.get('monbooru')}, {latest['tag_name']} came out {age(latest['published_at']) / 86400:.0f} days ago")
    demo = json.loads(get(f"https://api.github.com/repos/{os.environ.get('GITHUB_REPOSITORY', 'monbooru/demo')}/releases/latest")[1])
    if int(demo["tag_name"].lstrip("t")) > tpl.get("built", 0) and age(demo["published_at"]) > 3 * 3600:
        problems.append(f"the server has not taken template {demo['tag_name']}, published {age(demo['published_at']) / 3600:.0f} hours ago")
except Exception as e:
    problems.append(f"no demo status: {e}")
try:
    sv = json.loads(get("https://demo.monbooru.com/.demo/server.json")[1])
    if time.time() - sv["updated"] > 3 * 86400:
        problems.append(f"the server's last good update was {(time.time() - sv['updated']) / 86400:.0f} days ago")
    for h in sv.get("held", []):
        problems.append(f"held after a failed check: {h}")
    if time.mktime(time.strptime(sv["eol"], "%Y-%m-%d")) - time.time() < 30 * 86400:
        problems.append(f"NixOS {sv['nixos']} stops getting fixes on {sv['eol']}: move to the next version")
    gate, source = sv.get("gate", ""), (st.get("template") or {}).get("source", "")
    if gate and source and subprocess.run(["git", "diff", "--quiet", gate, source, "--", "gate"]).returncode != 0:
        problems.append(f"the server runs the gate of {gate[:10]}, the demo's is newer: deploy the new gate to the server")
    if sv.get("closed") and time.time() - sv.get("closed_since", 0) > 3 * 3600:
        problems.append(f"the demo has been closed ({sv['closed']}) for {(time.time() - sv['closed_since']) / 3600:.0f} hours")
    docs = json.loads(get("https://api.github.com/repos/monbooru/mondocs/releases/latest")[1])
    if sv.get("sites", {}).get("docs") != docs["tag_name"] and age(docs["published_at"]) > 3 * 3600:
        problems.append(f"the server has not taken docs {docs['tag_name']}, published {age(docs['published_at']) / 3600:.0f} hours ago")
    if sv["disk_percent"] >= 80:
        problems.append(f"the server's disk is {sv['disk_percent']}% full")
except Exception as e:
    problems.append(f"no server status: {e}")
for p in problems:
    print(f"::error::{p}")
print("all good" if not problems else f"{len(problems)} problems")
sys.exit(1 if problems else 0)
