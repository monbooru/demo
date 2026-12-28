#!/usr/bin/env python3
"""routes.py TAG: print the route patterns of monbooru at TAG, with those
of the shared modules at the versions its go.mod names, one
"METHOD /path" a line."""
import io
import re
import sys
import tarfile
import urllib.request
import zipfile

ROUTE = re.compile(rb'\brt\.[A-Za-z]+\(\s*"(GET|POST|PUT|PATCH|DELETE) (/[^"]*)"')
CONST = re.compile(rb'\b[a-zA-Z]+Route\s*=\s*"(/[^"]*)"')


def fetch(url):
    with urllib.request.urlopen(url, timeout=120) as r:
        return r.read()


def scan(name, data):
    if not name.endswith(".go") or name.endswith("_test.go"):
        return set()
    found = {f"{m.group(1).decode()} {m.group(2).decode()}" for m in ROUTE.finditer(data)}
    return found | {f"GET {m.group(1).decode()}" for m in CONST.finditer(data)}


tag = sys.argv[1]
routes, gomod = set(), b""
with tarfile.open(fileobj=io.BytesIO(fetch(f"https://codeload.github.com/monbooru/monbooru/tar.gz/refs/tags/{tag}"))) as t:
    for m in t.getmembers():
        if not m.isfile():
            continue
        data = t.extractfile(m).read()
        if m.name.count("/") == 1 and m.name.endswith("/go.mod"):
            gomod = data
        routes |= scan(m.name, data)
for mod, ver in re.findall(rb"github\.com/monbooru/(moncore|monwire) (v\S+)", gomod):
    with zipfile.ZipFile(io.BytesIO(fetch(f"https://proxy.golang.org/github.com/monbooru/{mod.decode()}/@v/{ver.decode()}.zip"))) as z:
        for n in z.namelist():
            routes |= scan(n, z.read(n))
if not routes:
    sys.exit(f"routes.py: no route found in monbooru {tag}")
print("\n".join(sorted(routes)))
