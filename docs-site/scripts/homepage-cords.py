#!/usr/bin/env python3
"""Draws the homepage's three cord figures and writes them into docs/index.html.

  python3 docs-site/scripts/homepage-cords.py

The race: both agents start and finish at the same eyelets, and the LENGTH of
each cord is the tokens that agent used, to scale. The tangle's shape is fixed
below; only its size is solved, so a new benchmark means editing OG_TOKENS and
OC_TOKENS and running this again. (The drawing speed, one second per minute of
task time, is --og-s / --oc-s in the page's CSS.)

The hanging cords: a schematic of what each turn sends, not a measurement.

The way in: a real source tree, one stitch per file, and the route Ogcode's map
and outline tools give through it. The counts are real; the curve is drawn.

Standard library only. Output goes between the <!-- cords:NAME --> markers.
"""
import math
import pathlib
import re

from cordlib import Cord, bridges, flatten, length

# Median tokens per run, wire-measured:
# benchmark/examples/ollama-quant-policy/raw.jsonl -> tokens_wire.total
OG_TOKENS = 1_024_368
OC_TOKENS = 2_801_048

PAGE = pathlib.Path(__file__).resolve().parents[2] / 'docs' / 'index.html'

SCENES = {
    'wide': dict(
        w=1240, h=440, start=(16, 220), end=(1224, 220), stroke=17, wander=140,
        cord='M16 220 C180 220 300 262 440 262 C560 262 648 226 648 158 C648 120 620 94 584 94 '
             'C548 94 520 120 520 158 C520 226 620 262 760 262 C920 262 1040 220 1224 220',
        p=dict(e=0.4962, n=5.3586, t0=3.396, r1=0.0944, rk=1.3003, rf=4.7139, n2=1.2787, t1=0.6585, q=0.0075, sq=0.9068, s=0.2055, wa=0.5626, wk=0.7364, wf=0.8888, wb=0.8914, vk=0.9343, vf=3.1906)),
    'compact': dict(
        w=620, h=420, start=(18, 214), end=(602, 214), stroke=15, wander=60,
        cord='M18 214 C110 214 160 256 232 256 C302 256 352 222 352 166 C352 130 326 106 294 106 '
             'C262 106 236 130 236 166 C236 222 296 256 370 256 C460 256 510 214 602 214',
        p=dict(e=0.5112, n=5.1767, t0=4.2432, r1=0.2887, rk=2.097, rf=1.1106, n2=2.0, t1=1.793, q=0.2423, sq=1.0506, s=0.4151, wa=0.0502, wk=2.2462, wf=0.7173, wb=0.6018, vk=1.8666, vf=6.0684)),
}


def tangle(s, amp, n=1600):
    p, (sx, sy), (ex, _) = s['p'], s['start'], s['end']
    out = []
    for i in range(n):
        t = i / (n - 1)
        env = max(0.0, math.sin(math.pi * t)) ** p['e']
        th = 2 * math.pi * p['n'] * t + p['t0']
        th2 = -2 * math.pi * p['n2'] * t + p['t1']
        r = 1 + p['r1'] * math.sin(2 * math.pi * p['rk'] * t + p['rf'])
        along = r * math.cos(th) + p['q'] * math.cos(th2)
        across = (r * math.sin(th) + p['q'] * math.sin(th2)) * p['sq']
        prog = t + p['s'] * math.sin(2 * math.pi * t) / (2 * math.pi)
        wa = p['wa'] * math.sin(2 * math.pi * p['wk'] * t + p['wf'])
        wb = p['wb'] * math.sin(2 * math.pi * p['vk'] * t + p['vf'])
        out.append((sx + (ex - sx) * prog + env * (amp * along + wa * s['wander']),
                    sy + env * (amp * across + wb * 80)))
    return out


def solve(s, target):
    lo, hi = 0.0, 600.0
    for _ in range(40):
        mid = (lo + hi) / 2
        lo, hi = (mid, hi) if length(tangle(s, mid, 700)) < target else (lo, mid)
    return tangle(s, lo)


# ── The race ────────────────────────────────────────────────────────────────
def race(name):
    s = SCENES[name]
    us = Cord(flatten(s['cord']))
    them = Cord(solve(s, us.len * OC_TOKENS / OG_TOKENS))
    w = s['stroke']
    ys = [y for _, y in them.p + us.p]
    top, bottom = math.floor(min(ys) - w), math.ceil(max(ys) + w)
    eyelet = lambda p: f'<circle class="eye" cx="{p[0]}" cy="{p[1]}" r="{w * .82:.1f}"/>'
    tp, up = them.path(0, them.len, 20), us.path(0, us.len, 22)
    print(f'{name}: {us.len:.0f} vs {them.len:.0f} units, ratio {them.len / us.len:.4f}, '
          f'tokens {OC_TOKENS / OG_TOKENS:.4f}')
    pad = math.ceil(w * 1.2)
    return (f'<svg class="race race-{name}" viewBox="{-pad + 4} {top} {s["w"] + 2 * pad - 8} {bottom - top}" '
            f'style="--w:{w}px" aria-hidden="true" focusable="false">\n'
            f'<g class="them"><path class="run" pathLength="1" d="{tp}"/>{bridges(them, w)}</g>\n'
            f'<g class="us"><path class="gap run" pathLength="1" d="{up}"/>'
            f'<path class="run" pathLength="1" d="{up}"/>{bridges(us, w)}</g>\n'
            f'{eyelet(s["start"])}{eyelet(s["end"])}\n</svg>')


# ── The hanging cords ───────────────────────────────────────────────────────
def loop(x, y, k):
    """The recall loop: the same turn the hero cord and the logo make."""
    q = lambda *v: ' '.join(f'{(x if i % 2 == 0 else y) + n * k:.1f}' for i, n in enumerate(v))
    return (f'C{q(0, 10, 30, 44, 68, 44)} C{q(96, 44, 116, 24, 116, 0)} '
            f'C{q(116, -24, 96, -44, 68, -44)} C{q(30, -44, 0, -4, 0, 56)} ')


def hang(name, turns, w, pitch, stroke, grow, own, k):
    """One pair of cords per turn: everything so far, against this turn plus
    the notes it recalled (one loop each)."""
    x0 = (w - pitch * (turns - 1)) / 2 - 116 * k / 2 + stroke * .7
    bar, rise = stroke * 2, stroke * 1.2
    recalled = [0, 1, 1, 2, 1, 2, 2, 1]
    out, deepest = [f'<path class="rail" d="M{stroke} {bar:.0f}H{w - stroke}"/>'], 0
    for i in range(turns):
        x = x0 + pitch * i
        gx, ox = x - stroke * 1.35, x + stroke * 1.35
        deep = own + grow * i
        deepest = max(deepest, deep)
        lip = lambda cx: f'<path class="gap" d="M{cx:.1f} {bar - stroke:.1f}V{bar + stroke:.1f}"/>'
        out.append(f'<g class="most">{lip(gx)}<path d="M{gx:.1f} {bar - rise:.1f}V{bar + deep:.1f}"/></g>')
        y = bar + own * .42
        d = f'M{ox:.1f} {bar - rise:.1f}L{ox:.1f} {y:.1f} '
        pts, patches = [(ox, bar - rise), (ox, y)], ''
        for _ in range(recalled[i % 8]):
            c = y + 50 * k
            turn = f'M{ox:.1f} {y:.1f} ' + loop(ox, c, k)
            patches += bridges(Cord(flatten(turn, 60)), stroke, stroke * .3)
            d += loop(ox, c, k)
            y = c + 56 * k + stroke * 1.1
            d += f'L{ox:.1f} {y:.1f} '
        d += f'L{ox:.1f} {y + own * .42:.1f}'
        out.append(f'<g class="ours">{lip(ox)}<path d="{d}"/>{patches}</g>')
    h = bar + deepest + stroke
    return (f'<svg class="hang hang-{name}" viewBox="0 0 {w} {h:.0f}" style="--w:{stroke}px" aria-hidden="true" focusable="false">\n'
            + ''.join(out) + '\n</svg>')


# ── The way in ──────────────────────────────────────────────────────────────
# Every stitch is one file in the Go 1.26.5 source tree: the 12,745 files
# `ogcode index` would read there, counted per folder, then src/net, then
# src/net/http, at the levels codebase_map lists them. The last row is
# net/http/server.go as file_map outlines it: one stitch per declaration, as
# wide as the declaration is long.
TREE = [4025, 3333, 1178, 961, 510, 392, 382, 305, 224, 195, 160, 141, 94, 55, 48, 47, 46, 40, 39, 37, 34, 32,
        29, 28, 28, 28, 25, 23, 23, 22, 18, 17, 16, 16, 16, 14, 13, 13, 13, 13, 10, 10, 9, 8, 8, 8, 7, 7, 7, 6,
        5, 5, 4, 3, 2, 2, 2, 2, 2, 2, 1, 1, 1]
NET_AT = 5                                        # src/net, 392 files
NET = [114, 12, 3, 9, 8, 4, 8, 5, 229]            # http first, loose files last
HTTP = [6, 6, 3, 7, 3, 7, 6, 3, 2, 71]            # loose files last
SERVER_GO = 56                                    # server.go among those 71
DECLS = [int(n) for n in (
    '1 28 25 27 70 15 29 29 13 56 5 22 3 27 4 24 6 16 73 3 3 4 14 22 11 9 7 5 42 3 11 6 19 6 1 5 13 '
    '39 13 1 1 1 19 46 5 1 1 3 6 9 10 4 11 6 4 6 3 21 8 20 4 7 1 99 16 10 10 15 18 51 10 6 4 25 287 '
    '17 20 8 37 3 35 22 27 4 3 11 16 5 12 3 1 34 10 4 20 4 4 6 1 5 16 3 220 9 1 9 6 3 3 3 22 17 24 14 '
    '11 10 15 5 4 29 2 3 26 66 9 3 5 3 9 125 4 2 1 21 12 27 59 30 50 14 18 12 12 9 9 5 42 15 16 128 '
    '29 8 57 10 25 9 3 35 7 3 5 20 1 23 22 1 24 3 73 37 24 33 28 12 6 6 3 3 16 7 11 11 9 33 7 12 5 1 '
    '24 18 3 9 6 51 11 1 7 1 11 16 5 7 4 1 2 12 8 5 13 5 4 9 6 6 6 6 8 10 9 8 '
).split()]
SHUTDOWN, FIRST = 152, 3130                       # func (*Server) Shutdown, lines 3130 to 3186
LINES = 4073                                      # in server.go, blank lines included

DIVE = {
    # x0..x1 is the cloth; the labels sit left of it, or above each row.
    'wide': dict(w=1240, x0=252, x1=1240, top=62, field=286, gaps=(70, 72, 116), row=42, stroke=12, gut=7,
                 net_rows=4, http_rows=3, dash=.62),
    'compact': dict(w=350, x0=0, x1=350, top=136, field=400, gaps=(100, 108, 100), row=40, stroke=8, gut=4,
                    net_rows=7, http_rows=4, dash=.62),
}


def squarify(sizes, x, y, w, h):
    """Folders as blocks whose area is their file count, largest first."""
    out, todo = [], list(sizes)
    scale = w * h / sum(todo)
    while todo:
        short, row, best = min(w, h), [], math.inf
        while todo:
            t = row + [todo[0] * scale]
            worst = max(max(short * short * a / sum(t) ** 2, sum(t) ** 2 / (short * short * a)) for a in t)
            if row and worst > best:
                break
            row, best = t, worst
            todo.pop(0)
        deep, at = sum(row) / short, 0
        for a in row:
            side = a / deep
            out.append((x, y + at, deep, side) if w >= h else (x + at, y, side, deep))
            at += side
        x, y, w, h = (x + deep, y, w - deep, h) if w >= h else (x, y + deep, w, h - deep)
    return out


n1 = lambda v: f'{v:.1f}'.rstrip('0').rstrip('.')


def stitches(n, x, y, cols, px, py, dash):
    """n files as rows of dashes: each subpath is one row, exactly k dashes long."""
    out = []
    for r in range(math.ceil(n / cols)):
        k = min(cols, n - r * cols)
        out.append(f'M{n1(x)} {n1(y + r * py)}h{n1((k - 1) * px + dash)}')
    return ''.join(out)


def field(s):
    """The whole tree, at the largest stitch that still fits every folder's
    files inside that folder's own block. A block that comes out too tight for
    its count is given a little more of the cloth, and the rest give it up."""
    gut, dash, best = s['gut'], s['dash'], None
    px = math.sqrt((s['x1'] - s['x0']) * s['field'] / sum(TREE) / 1.22)
    while not best:
        py = px * 1.22
        need = [n * px * py + 2.2 * gut * math.sqrt(n * px * py) + gut * gut for n in TREE]
        for _ in range(60):
            blocks = squarify(need, s['x0'], s['top'], s['x1'] - s['x0'] + gut, s['field'] + gut)
            fit, tight = [], 0
            for i, (n, (x, y, w, h)) in enumerate(zip(TREE, blocks)):
                cols = int((w - gut + px * (1 - dash)) / px + 1e-6)
                if cols < 1 or (math.ceil(n / cols) - 1) * py + px * .5 > h - gut + .01:
                    need[i] *= 1.02
                    tight += 1
                fit.append((n, x, y, max(cols, 1)))
            if not tight:
                best = px, py, fit
                break
            need.sort(reverse=True)               # squarify wants them largest first
        px *= .995
    return best


def strip(sizes, s, y, rows):
    """One level as a single band: folders in columns, a gap between them."""
    cols = [math.ceil(n / rows) for n in sizes]
    px = (s['x1'] - s['x0']) / (sum(cols) + .9 * (len(cols) - 1) - (1 - s['dash']))
    out, x = [], s['x0']
    for n, c in zip(sizes, cols):
        out.append((n, x, c))
        x += (c + .9) * px
    return px, s['row'] / (rows - .55), out


def dive(name):
    s = DIVE[name]
    w, half = s['stroke'], s['stroke'] / 2
    px, py, fit = field(s)
    sw = px * .5
    quiet = ''.join(stitches(n, x, y + sw / 2, c, px, py, px * s['dash']) for i, (n, x, y, c) in enumerate(fit) if i != NET_AT)
    _, nx, ny, nc = fit[NET_AT]
    nr = math.ceil(TREE[NET_AT] / nc)
    box = [(nx, ny, (nc - 1) * px + px * s['dash'], (nr - 1) * py + sw)]
    art = [f'<path class="st" style="--p:{n1(px * s["dash"])} {n1(px * (1 - s["dash"]))};--s:{n1(sw)}px" d="{quiet}"/>']
    lit = [f'<path class="st lit" style="--p:{n1(px * s["dash"])} {n1(px * (1 - s["dash"]))};--s:{n1(sw)}px;--t:@0" d="{stitches(392, nx, ny + sw / 2, nc, px, py, px * s["dash"])}"/>']
    ys = [s['top'] + s['field'] + sum(s['gaps'][:i + 1]) + i * s['row'] for i in range(3)]

    # src/net, with http picked out
    qx, qy, bl = strip(NET, s, ys[0], s['net_rows'])
    def band(bl, qx, qy, y, rows, pick):
        sw2, d = qy * .42, qx * s['dash']
        cols = lambda n, x: ''.join(stitches(sum(1 for i in range(n) if i % rows == r), x, y + sw2 / 2 + r * qy, 999, qx, qy, d) for r in range(min(rows, n)))
        st = f'--p:{d:.2f} {qx - d:.2f};--s:{n1(sw2)}px'
        rest = ''.join(cols(n, x) for i, (n, x, c) in enumerate(bl) if i != pick)
        return st, sw2, d, rest, cols
    st, sw2, d, rest, cols = band(bl, qx, qy, ys[0], s['net_rows'], 0)
    art.append(f'<path class="st" style="{st}" d="{rest}"/>')
    n, x, c = bl[0]
    lit.append(f'<path class="st lit" style="{st};--t:@1" d="{cols(n, x)}"/>')
    box.append((x, ys[0], (c - 1) * qx + d, (s['net_rows'] - 1) * qy + sw2))

    # src/net/http, with server.go picked out
    qx, qy, bl = strip(HTTP, s, ys[1], s['http_rows'])
    st, sw2, d, rest, cols = band(bl, qx, qy, ys[1], s['http_rows'], None)
    art.append(f'<path class="st" style="{st}" d="{rest}"/>')
    n, x, c = bl[-1]
    fx, fy = x + (SERVER_GO // s['http_rows']) * qx, ys[1] + (SERVER_GO % s['http_rows']) * qy
    lit.append(f'<path class="st lit" style="{st};--t:@2" d="M{n1(fx)} {n1(fy + sw2 / 2)}h{n1(d)}"/>')
    box.append((fx, fy, d, sw2))

    # server.go, one stitch per declaration
    gap = (s['x1'] - s['x0']) / 1400
    unit = (s['x1'] - s['x0'] - gap * (len(DECLS) - 1)) / sum(DECLS)
    x, dashes = s['x0'], []
    for i, n in enumerate(DECLS):
        if i == SHUTDOWN:
            hit = (x, ys[2], n * unit, s['row'])
        dashes += [f'{max(n * unit, .5):.2f}', f'{gap:.2f}']
        x += n * unit + gap
    art.append(f'<path class="st" style="--p:{" ".join(dashes)};--s:{s["row"]}px" d="M{s["x0"]} {n1(ys[2] + s["row"] / 2)}H{s["x1"]}"/>')
    box.append(hit)

    # The cord: in at the question, round each folder it picks, out at the
    # lines it reads. Every turn comes in under its block and leaves across
    # the way it came, so each one ties a loop.
    wide, pad = name == 'wide', w * 1.15 + 3
    start, turns = (w * 1.2, 22 if wide else 16), []
    for i, (x, y, bw, bh) in enumerate(box[:3]):
        cx, cy = x + bw / 2, y + bh / 2
        rx, ry = bw / 2 + pad * (1 if i < 2 else 1.5), bh / 2 + pad * (1 if i < 2 else 1.7)
        way = -1 if i == 1 else 1                 # 1: in rightwards, round anticlockwise
        sq = (2 / 2.7, 2 / (4.5 if wide else 2.7), 1)[i]   # squared off, to clear the block's corners
        bow = lambda v: math.copysign(abs(v) ** sq, v) if abs(v) > 1e-9 else 0.0
        turns.append([(cx + way * rx * bow(math.cos(a)), cy + ry * bow(math.sin(a)))
                      for a in (math.pi / 2 - 1.5 * math.pi * k / 240 for k in range(241))])
    x, y, bw, bh = box[3]
    end = (x + bw / 2, y + bh + (50 if wide else 52))

    def bend(a, da, b, db, ka, kb=None):
        """A cubic from a, leaving along da, to b, arriving along db."""
        kb, r = kb or ka, math.dist(a, b)
        c, e = (a[0] + da[0] * r * ka, a[1] + da[1] * r * ka), (b[0] - db[0] * r * kb, b[1] - db[1] * r * kb)
        return flatten(f'M{a[0]} {a[1]} C{c[0]} {c[1]} {e[0]} {e[1]} {b[0]} {b[1]}')

    down, right, left = (0, 1), (1, 0), (-1, 0)
    if wide:
        mid = (s['x0'] + 330, s['top'] + 196)
        lead = bend(start, down, mid, right, .42, .46) + bend(mid, right, turns[0][0], right, .42, .34)
    else:
        far, back = (s['x1'] - 46, s['top'] + 118), (36, s['top'] + 262)
        lead = (bend(start, down, far, down, .5, .5) + bend(far, down, back, down, .42, .42)
                + bend(back, down, turns[0][0], right, .5, .4))
    pts = (lead + turns[0] + bend(turns[0][-1], down, turns[1][0], left, .34, .42)
           + turns[1] + bend(turns[1][-1], down, turns[2][0], right, .2 if wide else .3, .42)
           + turns[2] + bend(turns[2][-1], down, (end[0], box[3][1] + 6), down, .5, .62)
           + [end])
    pts = [p for i, p in enumerate(pts) if i == 0 or math.dist(p, pts[i - 1]) > 1e-6]
    c = Cord(pts)
    done = []
    for t in turns:                               # how far along the cord each loop closes
        k = min(range(len(pts)), key=lambda i: math.dist(pts[i], t[-1]))
        done.append(c.s[k] / c.len)
    lit = [l.replace(f'@{i}', f'{done[i]:.3f}') for i, l in enumerate(lit)]
    d = c.path(0, c.len, 19 if wide else 13)
    eye = lambda p: f'<circle class="eye" cx="{n1(p[0])}" cy="{n1(p[1])}" r="{w * .82:.1f}"/>'
    h = end[1] + w * 1.4
    pct = lambda v: f'{v / h * 100:.2f}%'
    if wide:                                      # each label is centred on its row
        at = [s['top'] + s['field'] * .86] + [y + s['row'] / 2 for y in ys] + [end[1]]
    else:                                         # each label stands on its row
        at = [s['top'] - 12, ys[0] - 14, ys[1] - 34, ys[2] - 12, end[1]]   # the third clears its loop
    SPOTS[name] = [pct(v) for v in at] + [f'{(s["w"] - end[0]) / s["w"] * 100:.2f}%']
    print(f'dive {name}: {c.len:.0f} units, {len(c.crossings())} crossings, box {box[3]}, rows {ys}, h {h:.0f}')
    return (f'<svg class="dive dive-{name}" viewBox="0 0 {s["w"]} {h:.0f}" style="--w:{w}px" aria-hidden="true" focusable="false">\n'
            + ''.join(art) + '\n' + ''.join(lit)
            + f'\n<g class="us"><path class="gap run" pathLength="1" d="{d}"/><path class="run" pathLength="1" d="{d}"/>{bridges(c, w, w * .42)}</g>'
            + eye(start) + eye(end) + '\n</svg>')

SPOTS = {}


def way_in():
    """Both drawings and the labels beside them, so every number on the page is
    one that was drawn."""
    art = dive('wide') + '\n' + dive('compact')
    rows = [(f'{sum(TREE):,} files', 'the whole tree'), (f'{sum(NET)} files', '<code>src/net</code>'),
            (f'{sum(HTTP)} files', '<code>net/http</code>'), (f'{LINES:,} lines', '<code>server.go</code>'),
            (f'{DECLS[SHUTDOWN]} lines to read', f'<code>Server.Shutdown</code><span class="at">, {FIRST:,} to {FIRST + DECLS[SHUTDOWN] - 1:,}</span>')]
    out = []
    for i, (big, small) in enumerate(rows):
        spot = f'--y:{SPOTS["wide"][i]};--yc:{SPOTS["compact"][i]}'
        if i == 4:
            spot += f';--r:{SPOTS["wide"][5]};--rc:{SPOTS["compact"][5]}'
        out.append(f'<li style="{spot}"><b>{big}</b> <span>{small}</span></li>')
    return art + '\n<ol class="dive-rows" role="list">\n' + '\n'.join(out) + '\n</ol>'


FIGURES = {
    'race': lambda: race('wide') + '\n' + race('compact'),
    'hang': lambda: hang('wide', 8, 1240, 152, 11, 46, 74, .42) + '\n'
                    + hang('compact', 5, 350, 72, 8, 52, 56, .29),
    'dive': way_in,
}

if __name__ == '__main__':
    html = PAGE.read_text()
    for name, draw in FIGURES.items():
        pat = re.compile(rf'(<!-- cords:{name} -->).*?(<!-- /cords:{name} -->)', re.S)
        html, n = pat.subn(lambda m: f'{m[1]}\n{draw()}\n{m[2]}', html)
        if n != 1:
            raise SystemExit(f'docs/index.html: expected one cords:{name} block, found {n}')
    PAGE.write_text(html)
