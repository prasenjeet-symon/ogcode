#!/usr/bin/env python3
"""Draws the README's pictures into assets/readme/.

  python3 docs-site/scripts/readme-art.py

The same cords as the homepage, from the same numbers (homepage-cords.py), each
on its own ground so it sits on GitHub's light and dark pages alike. Lettering
is turned into outlines, because GitHub will not load a font for a picture.

Needs fontTools and brotli: pip install fonttools brotli
"""
import importlib.util
import pathlib
import re

from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont

HERE = pathlib.Path(__file__).resolve()
ROOT = HERE.parents[2]
OUT = ROOT / 'assets' / 'readme'
spec = importlib.util.spec_from_file_location('cords', HERE.with_name('homepage-cords.py'))
cords = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cords)

PAGE = (ROOT / 'docs' / 'index.html').read_text()
MARK = 'M54 32A22 22 0 0 0 32 10A22 22 0 0 0 10 32A22 22 0 0 0 32 54A13 13 0 0 0 43 33'
MIST = dict(ground='#e6ece8', ink='#0f2b25', ink2='#3d5952', lichen='#93aba0', cord='#ff5e1f')
DEEP = dict(ground='#0f2b25', ink='#eef3f0', ink2='#b4c8bf', lichen='#5f8478', cord='#ff5e1f')

FONTS = {}
for key, file in (('bold', 'go-bold'), ('regular', 'go-regular'), ('mono', 'go-mono')):
    font = TTFont(ROOT / 'docs' / 'fonts' / f'{file}.woff2')
    FONTS[key] = font.getGlyphSet(), font.getBestCmap(), font['head'].unitsPerEm


def text(s, x, y, size, font='regular', track=0.0, anchor='start', fill='ink'):
    """A line of lettering as one outline, its baseline at y."""
    glyphs, cmap, em = FONTS[font]
    k, pen_x, spots = size / em, 0.0, []
    for ch in s:
        if ord(ch) not in cmap:
            raise SystemExit(f'the Go fonts have no {ch!r}')
        g = cmap[ord(ch)]
        spots.append((g, pen_x))
        pen_x += glyphs[g].width * k + track * size
    wide = pen_x - track * size
    x -= {'start': 0, 'middle': wide / 2, 'end': wide}[anchor]
    pen = SVGPathPen(glyphs, ntos=lambda v: f'{v:.1f}'.rstrip('0').rstrip('.'))
    for g, at in spots:
        glyphs[g].draw(TransformPen(pen, (k, 0, 0, -k, x + at, y)))
    return f'<path fill="var(--{fill})" d="{pen.getCommands()}"/>', wide


CSS = '''
.race path,.hang path,.dive path{fill:none;stroke-width:var(--w);stroke-linecap:round}
.x path{stroke-linecap:butt!important}
.them,.most{stroke:var(--lichen)}.us,.ours{stroke:var(--cord)}
.gap{stroke:var(--ground)}.race .gap{stroke-width:calc(var(--w) + 12px)}
.hang .gap{stroke-width:calc(var(--w) + 8px);stroke-linecap:butt}.hang .x .gap{stroke-width:calc(var(--w) + 7px)}
.dive .gap{stroke-width:calc(var(--w) + 10px)}
.hang .rail{stroke:var(--ink)}
.eye{fill:var(--ground);stroke:var(--ink);stroke-width:7}
.dive .st{stroke:var(--lichen);stroke-width:var(--s);stroke-dasharray:var(--p);stroke-linecap:butt}.dive .lit{stroke:var(--ink)}
'''
# The finished race is the resting picture, so a viewer that does not animate
# still shows it. Where animation runs, it is run again once from the start, one
# second per minute of task time.
_RACE = re.search(r'--og-s:\s*([\d.]+)s;\s*--oc-s:\s*([\d.]+)s', PAGE).groups()
RUN = ('''
.us{--dur:%(og)ss}.them{--dur:%(oc)ss}
.run{stroke-dasharray:1;animation:run var(--dur) linear 1s}
.x{animation:wait calc(var(--t)*var(--dur)) step-end 1s}
@keyframes run{from{stroke-dashoffset:1}to{stroke-dashoffset:0}}
@keyframes wait{from{opacity:0}to{opacity:0}}
@media (prefers-reduced-motion:reduce){.run,.x{animation:none}}
''') % {'og': _RACE[0], 'oc': _RACE[1]}


def place(svg, x, y, width):
    """Set one of the homepage's drawings into a panel. Returns its height too."""
    vb = [float(v) for v in re.search(r'viewBox="([^"]+)"', svg)[1].split()]
    h = width * vb[3] / vb[2]
    svg = svg.replace('<svg ', f'<svg x="{x}" y="{y}" width="{width}" height="{h:.1f}" overflow="visible" ', 1)
    return svg.replace(' aria-hidden="true" focusable="false"', ''), h, width / vb[2]


def panel(name, w, h, look, body, title, extra=''):
    tokens = ';'.join(f'--{k}:{v}' for k, v in look.items())
    svg = (f'<svg xmlns="http://www.w3.org/2000/svg" width="{w}" height="{h:.0f}" viewBox="0 0 {w} {h:.0f}" role="img" aria-label="{title}">'
           f'<style>svg{{{tokens}}}{CSS}{extra}</style>'
           f'<rect width="{w}" height="{h:.0f}" rx="{28 if w > 700 else 18}" fill="var(--ground)"/>\n{body}\n</svg>\n')
    (OUT / f'{name}.svg').write_text(svg)
    print(f'{name}.svg', f'{w} x {h:.0f}', f'{len(svg) / 1024:.0f} KB')


def brand(x, y, k):
    """The tile and the name."""
    word, _ = text('ogcode', x + 64 * k, y + 37 * k, 38 * k, 'bold', -.05)
    return (f'<rect x="{x}" y="{y}" width="{50 * k:.1f}" height="{50 * k:.1f}" rx="{14 * k:.1f}" fill="var(--cord)"/>'
            f'<path transform="translate({x + 7 * k:.1f} {y + 7 * k:.1f}) scale({36 * k / 64:.4f})" fill="none" stroke="#fff" stroke-width="8" stroke-linecap="round" d="{MARK}"/>{word}')


def key(x, y, size, who, what, colour, stack=False):
    """A length of cord, whose it is, and what it used."""
    a, aw = text(who, x + size * 2.5, y, size, 'bold', -.02)
    b, bw = (text(what, x + size * 2.5, y + size * 1.35, size * .9, fill='ink2') if stack
             else text(what, x + size * 2.5 + aw + size * .5, y, size, fill='ink2'))
    bar = f'<path d="M{x + size * .25:.1f} {y - size * .34:.1f}h{size * 1.5:.1f}" stroke="var(--{colour})" stroke-width="{size * .5:.1f}" stroke-linecap="round"/>'
    return bar + a + b, (max(aw, bw) if stack else aw + size * .5 + bw) + size * 2.5


# ── The hero: name, promise, race ───────────────────────────────────────────
HEADLINE = re.search(r'<h1 id="heroTitle">(.*?)</h1>', PAGE, re.S)[1]
USED = [(who, what.replace('&nbsp;', ' ')) for who, what in
        re.findall(r'<b>(ogcode|opencode)</b> <span>([^<]*tokens[^<]*)</span>', PAGE)]


def hero():
    alt = f'Ogcode. {HEADLINE} ' + '; '.join(f'{a}: {b}' for a, b in USED) + '.'
    for tone, look in (('light', MIST), ('dark', DEEP)):
        w, pad = 1280, 68
        size = 100
        while text(HEADLINE, 0, 0, size, 'bold', -.05)[1] > w - 2 * pad:
            size -= .5
        art, h, _ = place(cords.race('wide'), pad - 8, 268, w - 2 * pad + 16)
        y = 268 + h + 62
        one, wide = key(pad, y, 25, *USED[0], 'cord')
        two, _ = key(pad + wide + 56, y, 25, *USED[1], 'lichen')
        panel(f'hero-{tone}', w, y + 52, look,
              brand(pad, 58, 1) + text(HEADLINE, pad - 4, 222, size, 'bold', -.05)[0] + art + one + two, alt, RUN)

        w, pad = 640, 40
        words = HEADLINE.split()
        split = min(range(1, len(words)), key=lambda i: abs(len(' '.join(words[:i])) - len(' '.join(words[i:]))))
        lines = ' '.join(words[:split]), ' '.join(words[split:])
        size = 100
        while max(text(s, 0, 0, size, 'bold', -.05)[1] for s in lines) > w - 2 * pad:
            size -= .5
        size = min(size, 84)
        art, h, _ = place(cords.race('compact'), pad - 6, 322, w - 2 * pad + 12)
        y = 322 + h + 62
        panel(f'hero-{tone}-phone', w, y + 178, look,
              brand(pad, 42, 1.15) + text(lines[0], pad - 3, 192, size, 'bold', -.05)[0]
              + text(lines[1], pad - 3, 192 + size * 1.02, size, 'bold', -.05)[0] + art
              + key(pad, y, 30, *USED[0], 'cord', True)[0] + key(pad, y + 92, 30, *USED[1], 'lichen', True)[0], alt, RUN)


# ── Memory: what each turn sends ────────────────────────────────────────────
def memory():
    alt = ('One session, turn by turn: most agents send everything so far, so each cord hangs longer than the last. '
           'Ogcode sends this turn and the notes it recalls, so its cords stay short.')
    most, ours = 'Most agents send everything so far', 'Ogcode sends this turn and the notes it recalls'
    w, pad = 1280, 60
    art, h, _ = place(cords.hang('wide', 8, 1240, 152, 11, 46, 74, .42), pad, 40, w - 2 * pad)
    y = 40 + h + 58
    a, wide = key(pad, y, 24, '', ours, 'cord')
    panel('memory', w, y + 48, DEEP, art + a + key(pad + wide + 44, y, 24, '', most, 'lichen')[0], alt)
    w, pad = 390, 24
    art, h, _ = place(cords.hang('compact', 5, 350, 72, 8, 52, 56, .29), pad, 26, w - 2 * pad)
    y = 26 + h + 40
    panel('memory-phone', w, y + 78, DEEP, art + key(pad, y, 16.5, '', 'Ogcode sends this turn and its notes', 'cord')[0]
          + key(pad, y + 36, 16.5, '', most, 'lichen')[0], alt)


# ── Monorepo: the way in ────────────────────────────────────────────────────
def monorepo():
    ask = re.search(r'<p class="dive-ask">(.*?)</p>', PAGE)[1]
    rows = re.findall(r'<b>(.*?)</b> <span>(.*?)</span></li>', cords.way_in().replace('<span class="at">', '').replace('</span></span>', '</span>'))
    rows = [(big, re.findall(r'<code>(.*?)</code>(.*)|(.+)', small)[0]) for big, small in rows]
    assert len(rows) == 5
    alt = (f'{ask} In Go\'s own source tree the route is ' + ', then '.join(f'{b} ({c[0] or c[2]})' for b, c in rows) + '.')

    def label(x, y, big, small, parts, anchor, gap, short=False):
        code, rest, plain = parts
        out = text(big, x, y, big_size, 'bold', -.03, anchor)[0]
        if plain:
            return out + text(plain, x, y + gap, small, 'regular', 0, anchor, 'ink2')[0]
        rest = '' if short else rest
        tail = text(rest, 0, 0, small)[1] if rest else 0
        if anchor == 'end':
            return out + text(code, x - tail, y + gap, small * .96, 'mono', 0, 'end', 'ink2')[0] + (text(rest, x, y + gap, small, 'regular', 0, 'end', 'ink2')[0] if rest else '')
        return out + text(code, x, y + gap, small * .96, 'mono', 0, 'start', 'ink2')[0]

    w, pad, big_size = 1280, 56, 27
    art, h, k = place(cords.dive('wide'), pad, 48, w - 2 * pad)
    at = [float(v[:-1]) / 100 for v in cords.SPOTS['wide']]
    body = art + text(ask, pad + 42, 48 + 22 * k + 9, 27, 'bold', -.02)[0]
    for i, (big, small) in enumerate(rows):
        y = 48 + at[i] * h - 4
        body += (label(pad, y, big, 22, small, 'start', 29) if i < 4
                 else label(pad + (1 - at[5]) * (w - 2 * pad) - 34, y, big, 22, small, 'end', 29))
    panel('monorepo', w, 48 + h + 56, DEEP, body, alt)

    w, pad, big_size = 390, 20, 19.5
    art, h, k = place(cords.dive('compact'), pad, 26, w - 2 * pad)
    at = [float(v[:-1]) / 100 for v in cords.SPOTS['compact']]
    words, line = ask.split(), ''
    while text(f'{line} {words[0]}', 0, 0, 18.5, 'bold', -.02)[1] < w - 2 * pad - 32:
        line = f'{line} {words.pop(0)}'.strip()
    body = art + text(line, pad + 32, 41, 18.5, 'bold', -.02)[0] + text(' '.join(words), pad + 32, 66, 18.5, 'bold', -.02)[0]
    for i, (big, small) in enumerate(rows):
        y = 26 + at[i] * h - (26 if i < 4 else 2)
        if i == 4:
            body += label(pad + (1 - at[5]) * (w - 2 * pad) - 22, y, big, 15.5, small, 'end', 21)
        else:
            body += label(pad if i == 3 else w - pad, y, big, 15.5, small, 'start' if i == 3 else 'end', 21)
    panel('monorepo-phone', w, 26 + h + 34, DEEP, body, alt)


# ── Icons, straight from the homepage ───────────────────────────────────────
ICONS = ('edit', 'run', 'book', 'browse', 'media', 'plug', 'remember', 'laptop')


def icons():
    """The README floats each icon left of its text. The room to its right is
    part of the picture, and on phones so is room below, which keeps the longer
    wrap of the text in one column. The phone icon is one tone that reads on
    both of GitHub's themes, so it never depends on which one is showing."""
    for name in ICONS:
        art = re.search(rf'<symbol id="i-{name}" viewBox="0 0 48 48">(.*?)</symbol>', PAGE, re.S)[1]
        for kind, ink, h in (('light', MIST['ink'], 48), ('dark', DEEP['ink'], 48), ('phone', DEEP['lichen'], 85)):
            (OUT / f'{name}-{kind}.svg').write_text(
                f'<svg xmlns="http://www.w3.org/2000/svg" width="64" height="{h}" viewBox="0 0 64 {h}" fill="none" stroke="{ink}" '
                f'stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round">'
                + art.replace('class="a"', f'stroke="{MIST["cord"]}"') + '</svg>\n')


if __name__ == '__main__':
    OUT.mkdir(parents=True, exist_ok=True)
    hero()
    memory()
    monorepo()
    icons()
