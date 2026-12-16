#!/usr/bin/env python3
"""Draws the wordmark and lockup SVGs of docs/assets as outlines, so they need no font.

    pip install fonttools uharfbuzz
    python3 make-wordmark.py OUT_DIR Inter-Medium.otf NotoSansArabic-500.ttf

Inter Medium and Noto Sans Arabic Medium (a TTF, not WOFF) are both under the SIL
Open Font License 1.1, which allows embedding their outlines in a logo.
"""
import sys, uharfbuzz as hb
from fontTools.ttLib import TTFont
from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.pens.boundsPen import BoundsPen

def shape(path, text, size, x=0.0, y=0.0, tracking=0.0, lang=None, direction=None):
    blob = hb.Blob.from_file_path(path)
    face = hb.Face(blob); font = hb.Font(face)
    tt = TTFont(path); gs = tt.getGlyphSet(); upem = tt["head"].unitsPerEm
    buf = hb.Buffer(); buf.add_str(text); buf.guess_segment_properties()
    hb.shape(font, buf, {"kern": True, "liga": True})
    s = size / upem
    d = []; bounds = [1e9, 1e9, -1e9, -1e9]
    cx = x
    for info, pos in zip(buf.glyph_infos, buf.glyph_positions):
        name = tt.getGlyphName(info.codepoint)
        gx = cx + pos.x_offset * s; gy = y - pos.y_offset * s
        pen = SVGPathPen(gs, ntos=lambda v: ("%.2f" % v).rstrip("0").rstrip("."))
        gs[name].draw(TransformPen(pen, (s, 0, 0, -s, gx, gy)))
        c = pen.getCommands()
        if c: d.append(c)
        bp = BoundsPen(gs); gs[name].draw(TransformPen(bp, (s, 0, 0, -s, gx, gy)))
        if bp.bounds:
            b = bp.bounds
            bounds = [min(bounds[0], b[0]), min(bounds[1], b[1]), max(bounds[2], b[2]), max(bounds[3], b[3])]
        cx += pos.x_advance * s + tracking
    return " ".join(d), bounds, cx

INK, LIGHT = "#0B2B24", "#FFFFFF"
MARK = '''<rect width="80" height="80" rx="18" fill="#0F6E56"/>
  <polygon points="38,22 12,18 12,56 38,60" fill="#ffffff"/>
  <polygon points="42,22 68,18 68,56 42,60" fill="#ffffff"/>
  <rect x="17" y="28" width="15" height="3.5" rx="1.75" fill="#0F6E56"/>
  <rect x="17" y="36" width="11" height="3.5" rx="1.75" fill="#0F6E56"/>
  <rect x="17" y="44" width="15" height="3.5" rx="1.75" fill="#EF9F27"/>
  <circle cx="55" cy="39" r="8" fill="none" stroke="#0F6E56" stroke-width="3"/>
  <circle cx="55" cy="39" r="2.5" fill="#EF9F27"/>'''

def svg(w, h, body, title):
    return f'<svg xmlns="http://www.w3.org/2000/svg" width="{w:g}" height="{h:g}" viewBox="0 0 {w:g} {h:g}" role="img">\n  <title>{title}</title>\n  {body}\n</svg>\n'

out, INTER, NOTO = sys.argv[1:4]
pad = 4
# Latin wordmark, size 64
d, b, adv = shape(INTER, "dastur", 64, 0, 0, tracking=-0.6)
lw = b[2] - b[0]; lh = b[3] - b[1]
def word(fill, d, b, dx, dy):
    return f'<path transform="translate({dx:.2f} {dy:.2f})" fill="{fill}" d="{d}"/>'
for suffix, fill in (("", INK), ("-light", LIGHT)):
    W = lw + 2*pad; H = lh + 2*pad
    open(f"{out}/wordmark{suffix}.svg", "w").write(svg(round(W), round(H), word(fill, d, b, pad - b[0], pad - b[1]), "dastur"))
    # lockup: mark 80x80, word vertically centred on the badge, gap 22
    gap = 22
    base_dy = 40 - (b[1] + b[3]) / 2          # centre ascender..baseline box on y=40
    W2 = 80 + gap + lw; 
    open(f"{out}/logo-horizontal{suffix}.svg", "w").write(svg(round(W2 + 2), 80, f'<g>\n  {MARK}\n  </g>\n  ' + word(fill, d, b, 80 + gap - b[0], base_dy), "dastur"))
# Arabic wordmark, size 64
da, ba, adva = shape(NOTO, "دستور", 64, 0, 0)
aw = ba[2] - ba[0]; ah = ba[3] - ba[1]
for suffix, fill in (("", INK), ("-light", LIGHT)):
    open(f"{out}/wordmark-ar{suffix}.svg", "w").write(svg(round(aw + 2*pad), round(ah + 2*pad), word(fill, da, ba, pad - ba[0], pad - ba[1]), "دستور"))
print("latin", round(lw), round(lh), "arabic", round(aw), round(ah))
