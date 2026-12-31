#!/usr/bin/env -S uv run --quiet --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["cairosvg==2.8.2", "pillow==12.0.0"]
# ///
"""Draws the app icon from the desktop's (assets/logo.svg, with the colours of
assets/AppIcon.icon) into the asset catalogue: light, dark and tinted.

Full-bleed and opaque, as iOS wants them: it cuts the corners itself.
"""

import io
import re
from pathlib import Path

import cairosvg
from PIL import Image

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "ios/Godwit/Assets.xcassets/AppIcon.appiconset"
SIZE = 1024
WIDTH = 0.80  # of the bird, in the icon's width
PAPER, INK = "#fafafa", "#181818"
# The tinted icon is a greyscale one, which the system colours.
ICONS = {"AppIcon": (PAPER, INK), "AppIcon-dark": (INK, PAPER), "AppIcon-tinted": ("#000000", "#ffffff")}


def bird(colour):
    svg = (ROOT / "assets/logo.svg").read_text()
    svg = re.sub(r'fill="currentColor"', f'fill="{colour}"', svg)
    png = cairosvg.svg2png(bytestring=svg.encode(), output_width=4 * SIZE, output_height=4 * SIZE)
    image = Image.open(io.BytesIO(png)).convert("RGBA")
    image = image.crop(image.getbbox())
    width = round(SIZE * WIDTH)
    return image.resize((width, round(image.height * width / image.width)), Image.LANCZOS)


for name, (background, ink) in ICONS.items():
    icon = Image.new("RGB", (SIZE, SIZE), background)
    mark = bird(ink)
    icon.paste(mark, ((SIZE - mark.width) // 2, (SIZE - mark.height) // 2), mark)
    icon.save(OUT / f"{name}.png", optimize=True)
    print(OUT / f"{name}.png")
