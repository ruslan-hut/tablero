#!/usr/bin/env python3
"""Site icon `>_` in JetBrains Mono Bold: favicon.svg (both themes) and raster copies of the dark one.

python3 tools/favicon/favicon.py internal/web/static  (Pillow, fontTools + brotli for the woff2 font)
"""
import io
import sys
from pathlib import Path

from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont
from PIL import Image, ImageDraw, ImageFont

FONT = Path(__file__).resolve().parents[2] / "internal/web/static/fonts/JetBrainsMono-Bold.woff2"
TEXT = ">_"
DARK_BG, DARK_FG = "#0f120f", "#7fe05f"
LIGHT_BG, LIGHT_FG = "#f5f4ee", "#16702a"
BOX, RADIUS, INK = 32, 6, 0.72  # SVG units; INK — share of the box width the glyphs take


def layout(font):
    """Glyph outlines in font units with advances, and their ink bounds."""
    cmap, gs = font.getBestCmap(), font.getGlyphSet()
    bp, x, glyphs = BoundsPen(gs), 0, []
    for ch in TEXT:
        name = cmap[ord(ch)]
        gs[name].draw(TransformPen(bp, (1, 0, 0, 1, x, 0)))
        glyphs.append((name, x))
        x += font["hmtx"][name][0]
    return gs, glyphs, bp.bounds


def svg(font):
    gs, glyphs, (x0, y0, x1, y1) = layout(font)
    s = BOX * INK / (x1 - x0)
    dx = (BOX - (x1 - x0) * s) / 2 - x0 * s
    dy = (BOX + (y1 - y0) * s) / 2 + y0 * s  # font y grows up, SVG y down
    pen = SVGPathPen(gs, ntos=lambda v: f"{v:.2f}".rstrip("0").rstrip("."))
    for name, x in glyphs:
        gs[name].draw(TransformPen(pen, (s, 0, 0, -s, dx + x * s, dy)))
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {BOX} {BOX}">'
            f'<style>rect{{fill:{DARK_BG}}}path{{fill:{DARK_FG}}}'
            f'@media (prefers-color-scheme:light){{rect{{fill:{LIGHT_BG}}}path{{fill:{LIGHT_FG}}}}}</style>'
            f'<rect width="{BOX}" height="{BOX}" rx="{RADIUS}"/><path d="{pen.getCommands()}"/></svg>\n')


def png(font, size, rounded):
    """Dark variant, drawn at 8x and downscaled."""
    _, glyphs, (x0, y0, x1, y1) = layout(font)
    big = size * 8
    s = big * INK / (x1 - x0)
    img = Image.new("RGBA", (big, big), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    d.rounded_rectangle([0, 0, big - 1, big - 1], radius=big * RADIUS / BOX if rounded else 0, fill=DARK_BG)
    pil = ImageFont.truetype(str(FONT), round(font["head"].unitsPerEm * s))
    d.text(((big - (x1 - x0) * s) / 2 - x0 * s, (big + (y1 - y0) * s) / 2 + y0 * s), TEXT,
           font=pil, fill=DARK_FG, anchor="ls")
    return img.resize((size, size), Image.LANCZOS)


def main(out):
    out = Path(out)
    font = TTFont(FONT)
    (out / "favicon.svg").write_text(svg(font))
    ico = io.BytesIO()
    png(font, 32, True).save(ico, format="ICO", sizes=[(16, 16), (32, 32)], append_images=[png(font, 16, True)])
    (out / "favicon.ico").write_bytes(ico.getvalue())
    png(font, 180, False).convert("RGB").save(out / "apple-touch-icon.png", optimize=True)
    for n in (192, 512):
        png(font, n, False).convert("RGB").save(out / f"icon-{n}.png", optimize=True)


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else ".")
