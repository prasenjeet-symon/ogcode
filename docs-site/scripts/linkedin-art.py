#!/usr/bin/env python3
"""Draws the LinkedIn kit into assets/linkedin/.

  python3 docs-site/scripts/linkedin-art.py

  logo.png            Page logo, 800 x 800 (LinkedIn asks for 400 x 400)
  cover.png           Page cover, 1512 x 256 at double size
  profile-banner.png  a matching banner for a personal profile, 1584 x 396 at double size
  post-*.png          one image per post, 1080 x 1350 at double size
  carousel.pdf        the same images as one document post

Headline, styles, icons, drawings and benchmark rows all come from
docs/index.html, so run homepage-cords.py first and this after. Needs Chrome;
set CHROME to its binary if it is not in the usual macOS place.
"""
import importlib.util
import os
import pathlib
import re
import subprocess
import tempfile

from cordlib import Cord, bridges, flatten

HERE = pathlib.Path(__file__).resolve()
ROOT = HERE.parents[2]
DOCS, OUT = ROOT / 'docs', ROOT / 'assets' / 'linkedin'
CHROME = os.environ.get('CHROME', '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome')
spec = importlib.util.spec_from_file_location('cords', HERE.with_name('homepage-cords.py'))
cords = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cords)

PAGE = (DOCS / 'index.html').read_text()
one = lambda pat: re.search(pat, PAGE, re.S)[1]
HEADLINE = one(r'<h1 id="heroTitle">(.*?)</h1>')
TITLE = lambda i: one(rf'<h2 id="{i}">(.*?)</h2>')
SPRITE = re.search(r'<svg class="sprite".*?</svg>', PAGE, re.S)[0]
MARK = '<svg viewBox="0 0 64 64"><path d="M54 32A22 22 0 0 0 32 10A22 22 0 0 0 10 32A22 22 0 0 0 32 54A13 13 0 0 0 43 33"/></svg>'
BRAND = f'<p class="brand"><span class="brand-mark">{MARK}</span><span class="brand-name">ogcode</span></p>'

# The homepage's own rules up to its first breakpoint, then what a card adds.
CSS = one(r'<style>(.*?)</style>').split('@media')[0].replace("'/fonts/", f"'{(DOCS / 'fonts').as_uri()}/") + '''
*, *::before, *::after { animation: none !important; transition: none !important; }
html, body { overflow: visible; -webkit-print-color-adjust: exact; print-color-adjust: exact; }
.strand path { fill: none; stroke: var(--cord); stroke-width: var(--w); stroke-linecap: round; }
.strand .gap { stroke: var(--ground); stroke-width: calc(var(--w) + 11px); }
.strand .x path { stroke-linecap: butt; }

.logo { width: 400px; height: 400px; display: grid; place-items: center; background: var(--cord); }
.logo svg { width: 278px; fill: none; stroke: #fff; stroke-width: 8; stroke-linecap: round; }

.wide { position: relative; overflow: hidden; }
.wide .strand { position: absolute; inset: 0; }
.wide h1 { position: absolute; line-height: 1; white-space: nowrap; }
.wide .brand { position: absolute; }

.card { width: 1080px; height: 1350px; padding: 72px 72px 60px; display: flex; flex-direction: column; overflow: hidden; position: relative; background: var(--ground); color: var(--ink); break-after: page; }
.card:last-child { break-after: auto; }
.card .brand { gap: 18px; }
.card .brand-mark { width: 60px; height: 60px; border-radius: 18px; }
.card .brand-mark svg { width: 42px; height: 42px; }
.card .brand-name { font-size: 42px; }
.card :is(h1, h2) { margin-top: 52px; font-size: 108px; line-height: 1; letter-spacing: -.055em; }
.card .lead { margin-top: 30px; max-width: none; font-size: 40px; line-height: 1.36; }
.card .fig { flex: 1; min-height: 0; display: flex; flex-direction: column; justify-content: center; }
.card .fig { padding-top: 30px; }
.card .fig > svg { display: block; width: 100%; height: auto; }
.card .foot { display: flex; align-items: flex-end; justify-content: space-between; gap: 60px; font-size: 28px; line-height: 1.4; color: var(--ink-2); }
.card .foot b { color: var(--ink); font-size: 34px; letter-spacing: -.02em; line-height: 1.15; }
.card .key { grid-template-columns: 62px auto; column-gap: 20px; }
.card .key i { height: 17px; }
.card .key b { font-size: 46px; }
.card .key span { font-size: 36px; line-height: 1.3; color: var(--ink-2); }
.card .keys { display: grid; gap: 16px; margin-bottom: 44px; }
.card .keys.two { grid-template-columns: 1fr 1fr; }
.card .keys:not(.two) .key span { grid-column: auto; color: var(--ink); }

.card .rows { flex: 1; display: grid; align-content: space-evenly; margin: 20px 0 24px; }
.card .rows li { display: grid; grid-template-columns: 340px 1fr; gap: 52px; align-items: center; }
.card .rows svg { width: 340px; overflow: visible; margin: 0; }
.card h3 { font-size: 46px; line-height: 1.1; letter-spacing: -.035em; }
.card .rows p, .card .six p { margin-top: 12px; font-size: 32px; line-height: 1.36; color: var(--ink-2); }
.card .six { flex: 1; display: grid; align-content: space-evenly; margin: 24px 0; }
.card .six li { display: grid; grid-template-columns: 96px 1fr; gap: 0 36px; align-items: center; }
.card .six .ico { width: 96px; height: 96px; margin-left: -6px; }
.card .six p { margin-top: 6px; }

.card .bench { margin-top: 34px; }
.card .bench :is(th, td) { padding: 0; height: 103px; font-size: 38px; }
.card .bench thead :is(th, td) { height: 62px; font-size: 32px; vertical-align: top; }
.card .bench th[scope="row"] { font-size: 38px; width: 34%; }
.card .bench .num { width: 23.5%; }
.card .bench .diff { font-size: 52px; width: 19%; }
.card .foot { margin-top: auto; padding-top: 24px; }
.card .foot.why { font-size: 27px; gap: 90px; }

.dive-art { font-size: 30px; }
.dive-art .dive-ask { font-size: 32.5px; left: 54px; white-space: nowrap; }
.dive-art .dive-rows li { width: 24%; }
.dive-art .dive-rows b { font-size: 36px; }
.dive-art .dive-rows span, .dive-art .dive-rows code { font-size: 28px; }
.dive-art .dive-rows li:last-child { right: calc(var(--r) + 40px); width: auto; white-space: nowrap; }
.dive-art .at { display: none; }

.card.bright h2 { font-size: 122px; }
.card.bright > :not(svg) { position: relative; z-index: 1; }
.card.bright .brand-mark { background: var(--spruce); }
.card.bright .install-cmd { align-self: flex-start; margin-top: 52px; padding: 0 44px; min-height: 104px; }
.card.bright .install-cmd code { font-size: 32px; }
.card.bright .lead { font-size: 44px; color: var(--ink); }
.card .close-mark { right: -250px; top: auto; bottom: -330px; width: 830px; transform: none; }
.card.bright .foot b { font-size: 52px; }
'''


def shoot(body, out, w, h):
    """One picture, at double size."""
    with tempfile.TemporaryDirectory() as tmp:
        run(page(body), tmp, f'--window-size={w},{h}', '--force-device-scale-factor=2', f'--screenshot={OUT / out}')
    size = (OUT / out).stat().st_size
    print(out, f'{2 * w} x {2 * h}', f'{size / 1024:.0f} KB')
    assert size < 3 * 1024 * 1024, 'LinkedIn takes 3 MB at most'


def page(body, css=''):
    return f'<!doctype html><html lang="en"><meta charset="utf-8"><title>Ogcode</title><style>{CSS}{css}</style><body>{SPRITE}{body}'


def run(html, tmp, *args):
    src = pathlib.Path(tmp, 'page.html')
    src.write_text(html)
    subprocess.run([CHROME, '--headless=new', '--use-mock-keychain', '--no-first-run', '--hide-scrollbars',
                    f'--user-data-dir={tmp}/profile', '--virtual-time-budget=2500', *args, src.as_uri()],
                   check=True, stderr=subprocess.DEVNULL)


# ── Covers: the cord runs out of the logo LinkedIn lays over the corner ─────
def turn(x, y, k):
    """The turn the hero cord and the logo make, standing on a line at y. Two in
    a row need 320k between them."""
    q = lambda *v: ' '.join(f'{(x if i % 2 == 0 else y) + n * k:.1f}' for i, n in enumerate(v))
    return (f'L{q(-144, 0)} C{q(-24, 0, 64, -36, 64, -104)} C{q(64, -142, 36, -168, 0, -168)} '
            f'C{q(-36, -168, -64, -142, -64, -104)} C{q(-64, -36, 36, 0, 176, 0)} ')


def strand(w, h, d, stroke):
    pts, at = [], None
    for op, rest in re.findall(r'([MLC])([^MLC]*)', d):
        v = [float(n) for n in re.findall(r'-?\d+\.?\d*', rest)]
        pts += flatten(f'M{at[0]} {at[1]} C{" ".join(map(str, v))}')[1:] if op == 'C' else [(v[0], v[1])]
        at = tuple(v[-2:])
    c = Cord([p for i, p in enumerate(pts) if i == 0 or p != pts[i - 1]])
    return (f'<svg class="strand" viewBox="0 0 {w} {h}" width="{w}" height="{h}" style="--w:{stroke}px">'
            f'<path d="{c.path(0, c.len, 12)}"/>{bridges(c, stroke, stroke * .4)}</svg>')


def split(line):
    """The headline on two lines of about the same length."""
    words = line.split()
    n = min(range(1, len(words)), key=lambda i: abs(len(' '.join(words[:i])) - len(' '.join(words[i:]))))
    return ' '.join(words[:n]) + '<br>' + ' '.join(words[n:])


def cover():
    """On a phone the logo reaches 370 across, so nothing to read sits left of that."""
    w, h, y = 1512, 256, 208
    d = f'M124 300 C124 244 150 {y} 236 {y} ' + ''.join(turn(x, y, .74) for x in (1140, 1377)) + f'L{w + 40} {y}'
    return (f'<div class="wide deep" style="width:{w}px;height:{h}px">{strand(w, h, d, 15)}'
            f'<h1 style="left:396px;top:44px;font-size:63px">{split(HEADLINE)}</h1></div>')


def banner():
    w, h, y = 1584, 396, 326
    d = f'M196 460 C196 372 240 {y} 380 {y} ' + ''.join(turn(x, y, 1.36) for x in (1366,)) + f'L{w + 60} {y}'
    return (f'<div class="wide deep" style="width:{w}px;height:{h}px">{strand(w, h, d, 20)}'
            f'<div style="position:absolute;left:440px;top:56px">{BRAND}</div>'
            f'<h1 style="left:437px;top:130px;font-size:76px">{split(HEADLINE)}</h1></div>')


# ── Posts ───────────────────────────────────────────────────────────────────
def card(ground, body, foot, cls=''):
    return f'<section class="card {ground}">{BRAND}{body}<div class="foot {cls}"><span>{foot}</span><b>ogcode.in</b></div></section>'


def intro():
    used = re.findall(r'<b>(ogcode|opencode)</b> <span>([^<]*tokens) in ([^<]*)</span>', PAGE)
    keys = ''.join(f'<div class="key{" ours" if who == "ogcode" else ""}"><i></i><b>{who}</b><span>{tok}<br>{t}</span></div>' for who, tok, t in used)
    return card('', f'<h1>{HEADLINE}</h1><div class="fig">{cords.race("compact")}</div><div class="keys two">{keys}</div>',
                'One benchmark task, solved by both. Each cord is as long as the tokens it used.')


def memory():
    art = cords.hang('card', 6, 936, 153, 17, 74, 88, .56)
    return card('deep', f'<h2>{TITLE("why-title")}</h2><p class="lead">Ogcode keeps what matters as short notes, and brings back only the ones this turn needs.</p>'
                f'<div class="fig">{art}</div><div class="keys"><div class="key ours"><i></i><span>Ogcode sends this turn and its notes</span></div>'
                '<div class="key"><i></i><span>Most agents send everything so far</span></div></div>',
                'One session, turn by turn. A sketch, not a measurement.')


def documents():
    items = re.findall(r'<li>\s*(<svg.*?</svg>)\s*<h3>(.*?)</h3>', one(r'<ul class="trio docs-trio" role="list">(.*?)</ul>'), re.S)
    says = ('Tables, figures and footnotes stay with the page they belong to.',
            'It finds the clause you mean, without Microsoft Word.',
            'It queries the rows and answers from the real numbers.')
    rows = ''.join(f'<li>{art}<div><h3>{name}</h3><p>{say}</p></div></li>' for (art, name), say in zip(items, says, strict=True))
    return card('', f'<h2>{TITLE("documents-title")}</h2><ul class="docs-trio rows" style="gap:0">{rows}</ul>',
                'Ogcode reads PDF, Word and Excel files itself.')


def monorepo():
    cords.DIVE['wide'] = dict(w=936, x0=236, x1=936, top=84, field=262, gaps=(66, 76, 100), row=48, stroke=16, gut=5,
                              net_rows=4, http_rows=3, dash=.62)
    return card('deep', f'<h2 style="font-size:92px;margin-top:44px">{TITLE("monorepos-title")}</h2><div class="fig"><div class="dive-art">'
                f'<p class="dive-ask">{one(r"<p class=.dive-ask.>(.*?)</p>")}</p>{way_in()}</div></div>',
                'Go’s own source tree, one stitch for every file.')


def way_in():
    """way_in() without its phone drawing."""
    art = cords.way_in()
    return re.sub(r'<svg class="dive dive-compact".*?</svg>', '', art, flags=re.S)


def work():
    items = re.findall(r'<li>(<svg.*?</svg>)<h3>(.*?)</h3>', one(r'<ul class="can" role="list">(.*?)</ul>'), re.S)
    says = ('A normal edit, with a git diff you can review.', 'It reads the error and tries again.',
            'It clicks, types and checks results in your Chrome tabs.', 'Meetings, demos and screen recordings.',
            'Markdown skills, and MCP for the rest.', 'One Go binary with a web UI, and no account.')
    six = ''.join(f'<li>{icon}<div><h3>{name}</h3><p>{say}</p></div></li>' for (icon, name), say in zip(items, says, strict=True))
    return card('', f'<h2>{TITLE("agent-title")}</h2><ul class="six" role="list">{six}</ul>', 'You choose how much it may do on its own.')


def benchmark():
    rows = {r[0]: r for r in re.findall(
        r'<tr><th scope="row">(.*?)</th>.*?<td class="num ours">(.*?)</td><td class="num">(.*?)</td><td class="num diff">(.*?)</td></tr>', PAGE)}
    body = ''.join(f'<tr><th scope="row">{n}</th><td class="num ours">{a}</td><td class="num">{b}</td><td class="num diff">{d}</td></tr>'
                   for n, a, b, d in (rows[k] for k in ('Total cost', 'Task time', 'All tokens', 'Reasoning tokens', 'Peak memory', 'Turns')))
    return card('deep', f'<h2>{TITLE("benchmark-title")}</h2><table class="bench"><thead><tr><td></td><th class="num">ogcode</th><th class="num">opencode</th><th class="num"></th></tr></thead>'
                f'<tbody>{body}</tbody></table>',
                'One task, three runs each, both solved every run. Muse Ember 1.1, 16 December 2026. Cost is the total and the rest are medians. Ogcode’s project index was built beforehand and is not counted.', 'why')


def close():
    ring = re.search(r'<svg class="close-mark".*?</svg>', PAGE, re.S)[0]
    return (f'<section class="card bright">{ring}{BRAND}<h2>{TITLE("ctaTitle")}</h2><p class="lead">One Go binary, any model, your keys.</p>'
            '<div class="install-cmd"><code>curl -fsSL https://ogcode.in/install.sh | sh</code></div>'
            '<div class="foot"><b>ogcode.in</b></div></section>')


POSTS = [('1-introduction', intro), ('2-memory', memory), ('3-documents', documents), ('4-monorepo', monorepo),
         ('5-work', work), ('6-benchmark', benchmark), ('7-install', close)]

if __name__ == '__main__':
    OUT.mkdir(parents=True, exist_ok=True)
    shoot(f'<div class="logo">{MARK}</div>', 'logo.png', 400, 400)
    shoot(cover(), 'cover.png', 1512, 256)
    shoot(banner(), 'profile-banner.png', 1584, 396)
    cards = [(name, draw()) for name, draw in POSTS]
    for name, body in cards:
        shoot(body, f'post-{name}.png', 1080, 1350)
    with tempfile.TemporaryDirectory() as tmp:
        run(page(''.join(body for _, body in cards), '@page { size: 1080px 1350px; margin: 0; }'), tmp,
            '--no-pdf-header-footer', f'--print-to-pdf={OUT / "carousel.pdf"}')
    print('carousel.pdf', f'{(OUT / "carousel.pdf").stat().st_size / 1024:.0f} KB')
