#!/usr/bin/env python3
"""plan.py: decide whether the demo needs a new template. Prints the
latest monbooru and monloader tags and a key for what the template is
made of; with a release of this repo already holding that key, nothing
is built. Writes the answers to $GITHUB_OUTPUT."""
import hashlib
import json
import os
import subprocess
import urllib.request


def api(path):
    req = urllib.request.Request(f"https://api.github.com/{path}", headers={"Accept": "application/vnd.github+json"})
    if os.environ.get("GH_TOKEN"):
        req.add_header("Authorization", f"Bearer {os.environ['GH_TOKEN']}")
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.load(r)


mb = api("repos/monbooru/monbooru/releases/latest")["tag_name"]
ml = api("repos/monbooru/monloader/releases/latest")["tag_name"]
trees = subprocess.run(["git", "rev-parse", "HEAD:gallery", "HEAD:build", "HEAD:gate", "HEAD:test", "HEAD:.github/workflows/build.yml"],
                       capture_output=True, text=True, check=True).stdout.split()
key = hashlib.sha256(" ".join([mb, ml] + trees).encode()).hexdigest()[:16]
releases = api(f"repos/{os.environ['GITHUB_REPOSITORY']}/releases?per_page=30")
done = any(f"key: {key}" in (r.get("body") or "") for r in releases)
previous = next((r["tag_name"] for r in releases if not r.get("draft")), "")
build = os.environ.get("FORCE") == "true" or not done
out = {"monbooru": mb, "monloader": ml, "key": key, "build": str(build).lower(), "previous": previous}
print(" ".join(f"{k}={v}" for k, v in out.items()))
with open(os.environ.get("GITHUB_OUTPUT", os.devnull), "a") as f:
    f.writelines(f"{k}={v}\n" for k, v in out.items())
