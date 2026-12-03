#!/usr/bin/env python3
"""Default Open Graph picture, 1200x630, in the site's terminal look.

python3 tools/ogimage/ogimage.py internal/web/static/og.png  (Pillow; font: Menlo or JetBrains Mono TTF)
"""
import sys
from PIL import Image, ImageDraw, ImageFont

W, H = 1200, 630
BG, FG, DIM, ACCENT, LINE = "#0f120f", "#d5ddd0", "#8d9987", "#7fe05f", "#3a4635"


def font(size, bold=False):
    for path, idx in (("/System/Library/Fonts/Menlo.ttc", 1 if bold else 0),
                      ("/usr/share/fonts/truetype/jetbrains-mono/JetBrainsMono-Regular.ttf", 0),
                      ("DejaVuSansMono.ttf", 0)):
        try:
            return ImageFont.truetype(path, size, index=idx)
        except OSError:
            continue
    return ImageFont.load_default()


img = Image.new("RGB", (W, H), BG)
d = ImageDraw.Draw(img)
d.rectangle([24, 24, W - 25, H - 25], outline=LINE, width=2)
d.text((64, 70), "dev@localhost:~$", font=font(34), fill=DIM)
d.text((64, 170), "programmer.com.ua", font=font(84, True), fill=ACCENT)
d.text((64, 290), "хаб разработок: Go · Kotlin · 1С", font=font(40), fill=FG)
d.text((64, 350), "проекты · новости · архив с 2007", font=font(40), fill=FG)
d.text((64, 500), "$ ls ~/projects", font=font(34), fill=DIM)
d.rectangle([380, 504, 398, 540], fill=ACCENT)
img.save(sys.argv[1] if len(sys.argv) > 1 else "og.png", optimize=True)
