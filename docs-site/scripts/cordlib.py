"""Cord geometry shared by homepage-cords.py and blog-covers.py.

A cord is a polyline addressed by arc length. Where it crosses itself it goes
over and under in turn, the way a knot diagram is drawn: each crossing gets a
short patch of the upper strand with the ground showing either side of it.

Standard library only.
"""
import math
import re


def flatten(d, n=80):
    v = [float(x) for x in re.findall(r'-?\d+\.?\d*', d)]
    p, out = (v[0], v[1]), [(v[0], v[1])]
    for k in range(2, len(v), 6):
        a, b, c = (v[k], v[k + 1]), (v[k + 2], v[k + 3]), (v[k + 4], v[k + 5])
        for i in range(1, n + 1):
            t = i / n
            u = 1 - t
            out.append(tuple(u**3 * p[q] + 3 * u * u * t * a[q] + 3 * u * t * t * b[q] + t**3 * c[q] for q in (0, 1)))
        p = c
    return out


def length(pts):
    return sum(math.dist(a, b) for a, b in zip(pts, pts[1:]))


class Cord:
    """A polyline addressed by arc length."""

    def __init__(self, pts):
        self.p, self.s = pts, [0.0]
        for a, b in zip(pts, pts[1:]):
            self.s.append(self.s[-1] + math.dist(a, b))
        self.len = self.s[-1]

    def at(self, d):
        d = min(max(d, 0), self.len)
        lo, hi = 0, len(self.s) - 1
        while hi - lo > 1:
            m = (lo + hi) // 2
            lo, hi = (m, hi) if self.s[m] <= d else (lo, m)
        r = (d - self.s[lo]) / max(self.s[hi] - self.s[lo], 1e-9)
        a, b = self.p[lo], self.p[hi]
        return a[0] + (b[0] - a[0]) * r, a[1] + (b[1] - a[1]) * r

    def path(self, d0, d1, step):
        """Catmull-Rom through evenly spaced points, as cubic Béziers."""
        n = max(1, round((d1 - d0) / step))
        q = [self.at(d0 + (d1 - d0) * i / n) for i in range(-1, n + 2)]
        if d0 <= 0:
            q[0] = (2 * q[1][0] - q[2][0], 2 * q[1][1] - q[2][1])
        if d1 >= self.len:
            q[-1] = (2 * q[-2][0] - q[-3][0], 2 * q[-2][1] - q[-3][1])
        f = lambda v: f'{v:.1f}'.rstrip('0').rstrip('.')
        out = [f'M{f(q[1][0])} {f(q[1][1])}C']
        for i in range(1, n + 1):
            a, b, c, d = q[i - 1], q[i], q[i + 1], q[i + 2]
            out.append(' '.join(f(v) for v in (
                b[0] + (c[0] - a[0]) / 6, b[1] + (c[1] - a[1]) / 6,
                c[0] - (d[0] - b[0]) / 6, c[1] - (d[1] - b[1]) / 6, c[0], c[1])))
        return out[0] + ' '.join(out[1:])

    def crossings(self):
        """(arc length of first visit, of second visit, crossing angle)."""
        q = [self.at(self.len * i / 900) for i in range(901)]
        seg, hit = self.len / 900, []
        for i in range(900):
            (ax, ay), (bx, by) = q[i], q[i + 1]
            rx, ry = bx - ax, by - ay
            for j in range(i + 2, 900):
                (cx, cy), (dx, dy) = q[j], q[j + 1]
                if max(ax, bx) < min(cx, dx) or max(cx, dx) < min(ax, bx) or max(ay, by) < min(cy, dy) or max(cy, dy) < min(ay, by):
                    continue
                ex, ey = dx - cx, dy - cy
                den = rx * ey - ry * ex
                if abs(den) < 1e-9:
                    continue
                t = ((cx - ax) * ey - (cy - ay) * ex) / den
                u = ((cx - ax) * ry - (cy - ay) * rx) / den
                if 0 <= t < 1 and 0 <= u < 1:
                    hit.append(((i + t) * seg, (j + u) * seg, abs(math.atan2(den, rx * ex + ry * ey))))
        return hit


def bridges(c, w, gap=6):
    """Alternate over and under along the cord, as a knot diagram does. Each
    crossing gets a short patch of the upper strand with the ground showing
    either side of it. --t is when the drawing has reached both strands."""
    hits = c.crossings()
    visits = sorted([(h[0], k) for k, h in enumerate(hits)] + [(h[1], k) for k, h in enumerate(hits)])
    over = {}
    for n, (d, k) in enumerate(visits):
        if n % 2 == 0:
            over[k] = d
    out = []
    for k, (d0, d1, ang) in enumerate(hits):
        d = over.get(k, d0)
        # Far enough that the patch's square ends clear the lower strand,
        # however shallow the crossing.
        sin = max(math.sin(ang), .3)
        half = (w / 2 + gap) * abs(math.cos(ang)) / sin + w / 2 / sin + 2
        out.append(f'<g class="x" style="--t:{max(d0, d1) / c.len:.3f}">'
                   f'<path class="gap" d="{c.path(d - half, d + half, 14)}"/>'
                   f'<path d="{c.path(d - half - 1.5, d + half + 1.5, 14)}"/></g>')
    return ''.join(out)
