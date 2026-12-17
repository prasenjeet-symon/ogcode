#!/usr/bin/env python3
"""Draws the blog post covers into blog/public/media/covers/<post>.svg.

  python3 docs-site/scripts/blog-covers.py [post ...]

One picture per post, in the site's one-cord style: the cord carries the idea,
everything else is ink. Covers are 640 x 360; a post page crops them to 21:9,
so keep what matters between y = 45 and y = 315.

For a new post, add a function named after its file (dashes become
underscores), decorate it with @cover, and point the post's `hero` at the SVG.

Standard library only.
"""
import math
import pathlib
import sys

from cordlib import Cord, bridges, flatten, length

OUT = pathlib.Path(__file__).resolve().parents[2] / 'blog' / 'public' / 'media' / 'covers'

MIST, RAISE, SPRUCE, ORANGE = '#e6ece8', '#f6f9f7', '#0f2b25', '#ff5e1f'
# ground -> (ground, paper, ink, quiet, cord)
GROUNDS = {
    'raise': (RAISE, MIST, SPRUCE, '#93aba0', ORANGE),
    'lichen': ('#93aba0', RAISE, SPRUCE, '#93aba0', ORANGE),
    'deep': (SPRUCE, '#173831', MIST, '#5f8478', ORANGE),
    'bright': (ORANGE, MIST, SPRUCE, SPRUCE, MIST),
}
COVERS = {}


def cover(ground):
    def keep(draw):
        COVERS[draw.__name__.replace('_', '-')] = (ground, draw)
        return draw
    return keep


def strand(pts, w, cls='cord', step=14, gap=5, casing=True):
    """One cord, woven with itself. The casing is the sliver of ground that
    lifts it off what lies beneath; leave it out where that is not ground."""
    c = Cord(pts)
    d = c.path(0, c.len, step)
    under = f'<path class="gap" d="{d}"/>' if casing else ''
    return (f'<g class="{cls}" style="--w:{w}px">{under}<path d="{d}"/>'
            f'{bridges(c, w, gap)}</g>')


def over(pts, w, d0, d1, cls='cord'):
    """Bring one stretch of a cord back to the top."""
    d = Cord(pts).path(d0, d1, 10)
    return f'<g class="{cls} x" style="--w:{w}px"><path class="gap" d="{d}"/><path d="{d}"/></g>'


def coil(x0, x1, y, r, turns, squash=1.0, lean=0.0, n=900):
    """A running coil, like a telephone cord pulled out along y."""
    out = []
    for i in range(n):
        t = i / (n - 1)
        a = 2 * math.pi * turns * t - math.pi / 2
        env = min(1, t * turns * 1.1, (1 - t) * turns * 1.1)
        env = env * env * (3 - 2 * env)
        out.append((x0 + (x1 - x0) * t + env * r * math.cos(a) + lean * math.sin(a),
                    y - env * r * squash * (1 + math.sin(a))))
    return out


def eyelet(x, y, r=11):
    return f'<circle class="eye" cx="{x}" cy="{y}" r="{r}"/>'


def page(x, y, w, h, fold=24, label=''):
    return (f'<path class="ink paper" d="M{x + 10} {y}H{x + w - fold}L{x + w} {y + fold}V{y + h}H{x}V{y + 10}A10 10 0 0 1 {x + 10} {y}Z"/>'
            f'<path class="ink" d="M{x + w - fold} {y}V{y + fold}H{x + w}"/>'
            + (f'<text x="{x + 14}" y="{y + 32}">{label}</text>' if label else ''))


@cover('deep')
def last_message_not_memory():
    # Two handovers, to scale: a turn summary is a median 290 tokens, the last
    # message 648. Same thickness, so the length is the whole difference.
    summary = flatten('M58 112 C120 112 190 148 246 148 C282 148 300 128 300 104 C300 82 284 68 264 68 '
                      'C244 68 228 82 228 104 C228 128 250 148 286 148 C316 148 330 140 346 132')
    target = length(summary) * 648 / 290

    def wild(r):
        return [(58 + 524 * t + e * r * math.cos(a), 250 + e * (r * .74 * math.sin(a) + 16 * math.sin(5 * t + 1)))
                for t in (i / 1399 for i in range(1400))
                for a in (2 * math.pi * 3.6 * t + 3.4,) for e in (math.sin(math.pi * t) ** .7,)]
    lo, hi = 0.0, 200.0
    for _ in range(40):
        mid = (lo + hi) / 2
        lo, hi = (mid, hi) if length(wild(mid)) < target else (lo, mid)
    return strand(wild(lo), 14, 'quiet') + strand(summary, 14) + eyelet(58, 112) + eyelet(58, 250)


@cover('bright')
def long_session_beats_fresh():
    # One session that keeps going, over seven that each started again.
    long = coil(-170, 810, 196, 44, 8)
    stubs = ''
    for i in range(7):
        x = 46 + i * 84
        stubs += f'<path class="stub" d="M{x} 262H{x + 48}"/>' + eyelet(x, 262, 8)
    return stubs + strand(long, 16)


@cover('lichen')
def docx_without_word():
    # A .docx is a zip: so unzip it.
    cx, top, pull = 320, 46, 176
    out = page(206, top, 228, 266, 0)
    spread = 46
    left = [(cx - spread * (1 - t) ** 1.6, top + (pull - top) * t) for t in (i / 12 for i in range(13))]
    right = [(2 * cx - x, y) for x, y in left]
    line = lambda pts: 'M' + 'L'.join(f'{x:.1f} {y:.1f}' for x, y in pts)
    out += f'<path class="open" d="{line(left)}L' + 'L'.join(f'{x:.1f} {y:.1f}' for x, y in right[::-1]) + 'Z"/>'
    for k in range(9):
        t = (k + .4) / 9.4
        x, y = cx - spread * (1 - t) ** 1.6, top + (pull - top) * t
        out += f'<path class="tooth" d="M{x:.1f} {y:.1f}h-10M{2 * cx - x:.1f} {y:.1f}h10"/>'
    for k in range(9):
        y = pull + 22 + k * 12
        out += f'<path class="tooth" d="M{cx + (-9 if k % 2 else 0)} {y}h9"/>'
    for y, a, b in ((214, 228, 284), (238, 228, 272), (262, 228, 290), (286, 228, 262)):
        out += f'<path class="text" d="M{a} {y}H{b}M{2 * cx - b + 6} {y}H{2 * cx - a}"/>'
    out += f'<path class="ink slider" d="M{cx - 13} {pull - 12}H{cx + 13}L{cx + 9} {pull + 18}H{cx - 9}Z"/>'
    tab = flatten(f'M{cx} {pull + 4} C{cx + 6} {pull + 44} 372 226 430 226 C500 226 548 200 548 160 C548 132 528 116 506 116 '
                  'C484 116 464 132 464 160 C464 200 520 232 670 214')
    return out + strand(tab, 13, casing=False)


@cover('deep')
def context_budget_64k():
    # A window as wide as the spec sheet says, and how much of it is used well.
    out = '<path class="ink" d="M46 92H594A14 14 0 0 1 608 106V254A14 14 0 0 1 594 268H46A14 14 0 0 1 32 254V106A14 14 0 0 1 46 92Z"/>'
    for i in range(1, 16):
        x = 32 + 36 * i
        out += f'<path class="tick" d="M{x} 268V{286 if i % 4 else 300}"/>'
    d, y, x0, x1 = 'M68 120', 120, 68, 162
    for k in range(5):
        a, b = (x0, x1) if k % 2 == 0 else (x1, x0)
        s = 15 if b > a else -15
        d += f' C{a + (b - a) * .3} {y} {a + (b - a) * .7} {y} {b} {y}'
        if k < 4:
            d += f' C{b + s * 1.3} {y} {b + s * 1.3} {y + 30} {b} {y + 30}'
            y += 30
    d += f' C178 {y} 186 {y} 192 {y}'
    tidy = flatten(d, 24)
    loose = [(192 + 372 * t + e * 44 * math.cos(a), 180 + 60 * (1 - t) ** 6 + e * 46 * math.sin(a))
             for t in (i / 1199 for i in range(1200))
             for a in (2 * math.pi * 2.9 * t + 1.6,) for e in (min(1, t * 5) ** .7,)]
    return out + strand(loose, 11, 'quiet') + strand(tidy, 13) + '<path class="mark" d="M194 78V282"/>'


@cover('raise')
def pdfs_one_page_at_a_time():
    out = ''.join(page(x, 148, 112, 176, 24, n) for x, n in ((428, '10'), (388, '9'), (348, '8')))
    out += page(308, 78, 112, 246, 24, '7') + eyelet(366, 130, 9)
    tail = flatten('M366 130 C372 88 430 104 480 104 C522 104 546 88 546 66 C546 50 534 40 520 40 '
                   'C506 40 494 50 494 66 C494 88 530 108 670 100')
    out += strand(tail, 12, casing=False)
    return out + ''.join(page(x, 148, 112, 176, 24, n) for x, n in ((268, '6'), (228, '5'), (188, '4'), (148, '3')))


@cover('deep')
def spreadsheets_query_dont_read():
    X, Y = [150, 235, 320, 405, 490], [66, 113, 160, 207, 254, 301]
    out = '<path class="ink paper" d="M162 66H478A12 12 0 0 1 490 78V289A12 12 0 0 1 478 301H162A12 12 0 0 1 150 289V78A12 12 0 0 1 162 66Z"/>'
    out += ''.join(f'<path class="ink" d="M{x} 66V301"/>' for x in X[1:-1])
    out += ''.join(f'<path class="ink" d="M150 {y}H490"/>' for y in Y[1:-1])
    for i, x in enumerate(X[:-1]):
        if i == 2:
            continue
        out += f'<path class="head" d="M{x + 20} 89.500h{38}"/>'
        for j in range(1, 5):
            out += f'<path class="text" d="M{x + 20} {Y[j] + 23.5}h{[38, 46, 30, 42, 34][(i * 3 + j) % 5]}"/>'
    cx = 362.5
    out += f'<path class="cord-flat" d="M670 40C560 22 {cx} 16 {cx} 84V102"/>'
    out += f'<path class="cord-flat cut" d="M{cx} 84V105M{cx} 121V199M{cx} 215V264"/>'
    return out + eyelet(cx, 277, 12)


@cover('raise')
def hedit_no_worktrees():
    # Three agents, one file: they plait, they never overwrite.
    n = 1100

    def lane(phase):
        return [(x, 180 + 66 * math.sin(2 * math.pi * x / 330 + phase))
                for x in (-40 + 720 * i / (n - 1) for i in range(n))]
    a, b, c = lane(0), lane(2 * math.pi / 3), lane(4 * math.pi / 3)
    out = strand(a, 17, 'black') + strand(b, 17, 'quiet') + strand(c, 17)
    # Now bring each one back over where it should pass on top.
    strands = {'black': a, 'quiet': b, 'cord': c}
    hits = []
    for p, q in (('black', 'quiet'), ('black', 'cord'), ('quiet', 'cord')):
        A, B = strands[p], strands[q]
        for i in range(n - 1):
            if (A[i][1] - B[i][1]) * (A[i + 1][1] - B[i + 1][1]) < 0:
                hits.append((A[i][0], p, q))
    for k, (x, p, q) in enumerate(sorted(hits)):
        # In a three-strand plait the strand coming down goes over, then the
        # one coming up, in turn.
        A, B = strands[p], strands[q]
        i = min(range(n), key=lambda j: abs(A[j][0] - x))
        falling, rising = (p, q) if A[i][1] - A[i - 4][1] > B[i][1] - B[i - 4][1] else (q, p)
        top = falling if k % 2 == 0 else rising
        pts = strands[top]
        d = Cord(pts)
        at = d.s[i]
        out += over(pts, 17, at - 25, at + 25, top)
    return out


@cover('bright')
def memory_is_table_stakes():
    # A string round the finger.
    s = 6.4
    X, Y = lambda v: 320 + (v - 24) * s, lambda v: 190 + (v - 26) * s
    out = (f'<path class="finger" d="M{X(17)} 380V{Y(13.5)}A{7 * s} {7 * s} 0 0 1 {X(31)} {Y(13.5)}V380"/>'
           f'<path class="nail" d="M{X(20.6)} {Y(13.6)}C{X(20.8)} {Y(11)} {X(22)} {Y(9.6)} {X(24)} {Y(9.6)}"/>')
    P = lambda *v: ' '.join(f'{(X if i % 2 == 0 else Y)(n):.1f}' for i, n in enumerate(v))
    out += f'<g class="cord x" style="--w:16px"><path class="gap" d="M{P(16, 27.5)}H{X(32):.1f}"/><path d="M{P(17, 27.5)}H{X(31):.1f}"/></g>'
    bow = (f'M{P(24, 27.5)}C{P(19, 19.5, 5.5, 17.5, 5.5, 26)}C{P(5.5, 34.5, 19, 34, 24, 27.5)}'
           f'C{P(29, 19.5, 42.5, 17.5, 42.5, 26)}C{P(42.5, 34.5, 29, 34, 24, 27.5)}')
    tails = f'M{P(24, 27.5)}C{P(21, 32, 17, 36, 11, 38.5)}M{P(24, 27.5)}C{P(28, 33, 32, 38, 39.5, 37.5)}'
    return out + f'<g class="cord x" style="--w:16px"><path class="gap" d="{tails}"/><path class="round" d="{tails}"/><path class="gap" d="{bow}"/><path d="{bow}"/></g>'


@cover('deep')
def harness_sets_the_thinking():
    # Same start and finish. Orange takes the short route; the quiet cord
    # wanders the long one, at the median reasoning-token ratio (40,628 / 8,922).
    direct = flatten('M64 150 C210 138 420 140 576 150')
    target = length(direct) * 40628 / 8922

    def wander(amp):
        return [(64 + 512 * t,
                 150 + amp * (math.sin(math.pi * t) ** .55) * (1 + 0.55 * math.sin(29 * math.pi * t)))
                for t in (i / 1499 for i in range(1500))]

    lo, hi = 0.0, 160.0
    for _ in range(40):
        mid = (lo + hi) / 2
        lo, hi = (mid, hi) if length(wander(mid)) < target else (lo, mid)
    pts = wander(lo)
    ys = [y for _, y in pts]
    assert 45 <= min(ys) and max(ys) <= 312, (min(ys), max(ys))
    return strand(pts, 13, 'quiet') + strand(direct, 15) + eyelet(64, 150) + eyelet(576, 150)


def svg(name):
    ground, draw = COVERS[name]
    g, paper, ink, quiet, cord = GROUNDS[ground]
    return (
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 360" width="1280" height="720"><style>'
        'path,circle{fill:none;stroke-linecap:round;stroke-linejoin:round}'
        f'.ink{{stroke:{ink};stroke-width:6}}.paper{{fill:{paper}}}.slider{{fill:{paper}}}'
        f'.head{{stroke:{ink};stroke-width:10}}.text{{stroke:{quiet};stroke-width:7}}'
        f'.tick{{stroke:{ink};stroke-width:4}}.tooth{{stroke:{ink};stroke-width:5}}.open{{fill:{ink}}}'
        f'.mark{{stroke:{ink};stroke-width:6;stroke-dasharray:1 12}}'
        f'.stub{{stroke:{ink};stroke-width:12}}.finger{{fill:{paper if ground != "bright" else SPRUCE};stroke:none}}'
        f'.nail{{stroke:{ORANGE};stroke-width:8}}'
        f'.eye{{fill:{g};stroke:{ink};stroke-width:6}}'
        f'.cord path,.quiet path,.black path{{stroke-width:var(--w)}}'
        f'.cord path{{stroke:{cord}}}.quiet path{{stroke:{quiet}}}.black path{{stroke:{ink}}}'
        f'.cord .gap,.quiet .gap,.black .gap{{stroke:{g};stroke-width:calc(var(--w) + 11px)}}'
        f'.x path{{stroke-linecap:butt}}.x .round{{stroke-linecap:round}}'
        f'.cord-flat{{stroke:{cord};stroke-width:14}}.cut{{stroke-linecap:butt}}'
        f'text{{font:700 22px Go,ui-sans-serif,system-ui,sans-serif;fill:{ink}}}'
        f'</style><path style="fill:{g}" d="M0 0H640V360H0Z"/>{draw()}</svg>\n')


if __name__ == '__main__':
    OUT.mkdir(parents=True, exist_ok=True)
    for name in sys.argv[1:] or COVERS:
        (OUT / f'{name}.svg').write_text(svg(name))
        print(name)
