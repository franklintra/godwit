#!/usr/bin/env python3
"""Fills the Brands group of Godwit/Assets.xcassets: the mail providers' marks
that an account can show (AccountBrand.swift).

The desktop's marks are internal/icons/brands/*.png, 256 px on transparent,
redrawn for Godwit (Apache-2.0, as the rest of it). They are copied as they are,
so that an account looks the same on the Mac and on the phone. Proton has none
there: its mark is the vector of simple-icons (CC0-1.0), in Proton's purple.
The logos stay the trademarks of their owners; here they only say whose
account it is.

Usage: Tools/brand-icons.py   (needs bun, for the package)
"""
import json
import pathlib
import re
import shutil
import subprocess
import tempfile

ios = pathlib.Path(__file__).resolve().parent.parent
marks = ios.parent / "internal/icons/brands"
out = ios / "Godwit/Assets.xcassets/Brands"
SIMPLE_ICONS = "simple-icons@16.42.0"
VECTORS = {"proton": ("protonmail", "#6D4AFF")}
INFO = {"author": "brand-icons.py", "version": 1}


def write_json(path, value):
    path.write_text(json.dumps(value, indent=2) + "\n")


def imageset(brand, suffix, properties=None):
    folder = out / f"brand-{brand}.imageset"
    folder.mkdir()
    name = f"{brand}{suffix}"
    contents = {"images": [{"filename": name, "idiom": "universal"}], "info": INFO}
    if properties:
        contents["properties"] = properties
    write_json(folder / "Contents.json", contents)
    return folder / name


shutil.rmtree(out, ignore_errors=True)
out.mkdir(parents=True)
write_json(out / "Contents.json", {"info": INFO})
for png in sorted(marks.glob("*.png")):
    shutil.copyfile(png, imageset(png.stem, ".png"))

with tempfile.TemporaryDirectory() as tmp:
    pathlib.Path(tmp, "package.json").write_text('{"private": true}')
    subprocess.run(["bun", "add", "--ignore-scripts", SIMPLE_ICONS], cwd=tmp, check=True, stdout=subprocess.DEVNULL)
    for brand, (icon, colour) in VECTORS.items():
        svg = pathlib.Path(tmp, "node_modules/simple-icons/icons", icon + ".svg").read_text()
        path = re.search(r'<path d="([^"]+)"/>', svg).group(1)
        # The margin of the desktop's marks, about a tenth on each side.
        imageset(brand, ".svg", {"preserves-vector-representation": True}).write_text(
            f'<svg xmlns="http://www.w3.org/2000/svg" width="30" height="30" viewBox="0 0 30 30"><path fill="{colour}" transform="translate(3 3)" d="{path}"/></svg>\n')

known = set(re.findall(r'\("([a-z0-9]+)", "', (ios / "GodwitKit/Sources/GodwitKit/Accounts/AccountBrand.swift").read_text().split("domains")[0]))
drawn = {p.name.removeprefix("brand-").removesuffix(".imageset") for p in out.glob("*.imageset")}
if known != drawn:
    raise SystemExit(f"AccountBrand.all and the marks differ: {sorted(known ^ drawn)}")
print(f"{len(drawn)} marks in {out}")
