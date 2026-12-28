#!/usr/bin/env python3
"""newroutes.py NEW_MANIFEST OLD_MANIFEST: print the routes a visitor's
copy answers in the new template and not in the old one."""
import json
import sys

new = json.load(open(sys.argv[1]))["opened"]
try:
    old = set(json.load(open(sys.argv[2]))["opened"])
except (OSError, ValueError, KeyError):
    sys.exit(0)
for r in new:
    if r not in old:
        print(r)
