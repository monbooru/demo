#!/usr/bin/env python3
"""cut-ptr.py PTR_FOLDER: write gallery/ptr.sqlite, the part of a full PTR
index (monloader's ptr.sqlite) that covers the images of gallery/demo.zip,
so the demo's monloader can show its PTR panels without the whole index.
Run it where monloader keeps its index; the source is only read."""
import os
import sqlite3
import sys
import tempfile
import zipfile

here = os.path.dirname(os.path.abspath(__file__))
src = os.path.join(sys.argv[1] if len(sys.argv) > 1 else "/PTR", "ptr.sqlite")
out = os.path.join(here, "..", "gallery", "ptr.sqlite")
if not os.path.isfile(src):
    sys.exit(f"cut-ptr.py: no index at {src}")
with tempfile.TemporaryDirectory() as tmp, zipfile.ZipFile(os.path.join(here, "..", "gallery", "demo.zip")) as z:
    db = os.path.join(tmp, "monbooru.db")
    with open(db, "wb") as f:
        f.write(z.read("monbooru.db"))
    shas = [bytes.fromhex(r[0]) for r in sqlite3.connect(db).execute("SELECT sha256 FROM images WHERE is_missing = 0")]
s = sqlite3.connect(f"file:{src}?mode=ro", uri=True)
if os.path.exists(out):
    os.remove(out)
d = sqlite3.connect(out)
for (sql,) in s.execute("SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%' ORDER BY type = 'index'"):
    d.execute(sql)
hashes = []
for h in shas:
    row = s.execute("SELECT hash_id, hash FROM hashes WHERE hash = ?", (h,)).fetchone()
    if row:
        hashes.append(row)
d.executemany("INSERT INTO hashes VALUES (?, ?)", hashes)
tags = set()
for hid, _ in hashes:
    rows = s.execute("SELECT hash_id, tag_id FROM mappings WHERE hash_id = ?", (hid,)).fetchall()
    d.executemany("INSERT INTO mappings VALUES (?, ?)", rows)
    tags.update(t for _, t in rows)
for table, a, b in (("siblings", "bad_tag_id", "good_tag_id"), ("parents", "child_tag_id", "parent_tag_id")):
    for t in list(tags):
        rows = s.execute(f"SELECT {a}, {b} FROM {table} WHERE {a} = ? OR {b} = ?", (t, t)).fetchall()
        d.executemany(f"INSERT OR IGNORE INTO {table} VALUES (?, ?)", rows)
        for x, y in rows:
            tags.update((x, y))
for t in tags:
    row = s.execute("SELECT tag_id, tag FROM tags WHERE tag_id = ?", (t,)).fetchone()
    if row:
        d.execute("INSERT INTO tags VALUES (?, ?)", row)
d.executemany("INSERT INTO sync VALUES (?, ?)", s.execute("SELECT key, value FROM sync WHERE key IN ('schema', 'ready', 'cursor', 'blobs', 'address')").fetchall())
refused = [r[0] for r in d.execute("SELECT tag_id FROM tags WHERE tag LIKE 'rating:%' OR tag LIKE '%loli%'")]
for t in refused:
    for table, column in (("mappings", "tag_id"), ("siblings", "bad_tag_id"), ("siblings", "good_tag_id"),
                          ("parents", "child_tag_id"), ("parents", "parent_tag_id"), ("tags", "tag_id")):
        d.execute(f"DELETE FROM {table} WHERE {column} = ?", (t,))
d.commit()
d.execute("VACUUM")
d.close()
print(f"cut-ptr.py: {len(hashes)} of {len(shas)} images found, {len(tags) - len(refused)} tags, written to {os.path.normpath(out)}")
