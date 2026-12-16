#!/usr/bin/env python3
"""Draws the share card, docs/media/og.png (1200 x 630).

  python3 docs-site/scripts/og-card.py

It takes the headline and the benchmark cords straight from docs/index.html, so
run it again whenever either changes. Needs Chrome; set CHROME to its binary if
it is not in the usual macOS place.
"""
import os
import pathlib
import re
import subprocess
import tempfile

DOCS = pathlib.Path(__file__).resolve().parents[2] / 'docs'
CHROME = os.environ.get('CHROME', '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome')

page = (DOCS / 'index.html').read_text()
headline = re.search(r'<h1 id="heroTitle">(.*?)</h1>', page, re.S)[1]
race = re.search(r'<svg class="race race-wide".*?</svg>', page, re.S)[0].replace('<svg ', '<svg preserveAspectRatio="xMinYMid" ', 1)
used = re.findall(r'<b>(ogcode|opencode)</b> <span>([\d.]+M tokens)', page)

html = f'''<!doctype html><meta charset="utf-8"><style>
@font-face {{ font-family: Go; src: url('{(DOCS / 'fonts/go-regular.woff2').as_uri()}'); }}
@font-face {{ font-family: Go; font-weight: 700; src: url('{(DOCS / 'fonts/go-bold.woff2').as_uri()}'); }}
* {{ box-sizing: border-box; margin: 0; }}
body {{ --ground: #0f2b25; display: flex; flex-direction: column; width: 1200px; height: 630px; overflow: hidden; padding: 52px 64px 40px; background: var(--ground); color: #eef3f0; font: 400 28px/1.3 Go; }}
.brand {{ display: flex; align-items: center; gap: 15px; font-size: 36px; font-weight: 700; letter-spacing: -.05em; }}
.brand i {{ width: 52px; height: 52px; border-radius: 15px; display: grid; place-items: center; background: #ff5e1f; }}
.brand svg {{ width: 37px; fill: none; stroke: #fff; stroke-width: 8; stroke-linecap: round; }}
h1 {{ margin-top: 28px; font-size: 80px; line-height: 1; letter-spacing: -.055em; text-wrap: balance; }}
/* The race takes whatever height the headline leaves. */
.row {{ flex: 1; min-height: 0; display: flex; align-items: center; gap: 56px; padding-top: 24px; }}
.race {{ flex: 1; min-width: 0; height: 100%; overflow: visible; }}
.race path {{ fill: none; stroke-width: var(--w); stroke-linecap: round; }}
.race .gap {{ stroke: var(--ground); stroke-width: calc(var(--w) + 12px); }}
.race .x path {{ stroke-linecap: butt; }}
.race .them path:not(.gap) {{ stroke: #5f8478; }}
.race .us path:not(.gap) {{ stroke: #ff5e1f; }}
.race .eye {{ fill: var(--ground); stroke: #e6ece8; stroke-width: 8; }}
dl {{ flex: none; }}
dt {{ display: flex; align-items: center; gap: 12px; font-weight: 700; }}
dt::before {{ content: ""; width: 36px; height: 12px; border-radius: 12px; background: #5f8478; }}
dt:first-of-type::before {{ background: #ff5e1f; }}
dd {{ color: #b4c8bf; }}
dd + dt {{ margin-top: 26px; }}
</style>
<div class="brand"><i><svg viewBox="0 0 64 64"><path d="M54 32A22 22 0 0 0 32 10A22 22 0 0 0 10 32A22 22 0 0 0 32 54A13 13 0 0 0 43 33"/></svg></i>ogcode</div>
<h1>{headline}</h1>
<div class="row">{race}
<dl>{''.join(f'<dt>{who}</dt><dd>{n}</dd>' for who, n in used)}</dl></div>'''

with tempfile.TemporaryDirectory() as tmp:
    src = pathlib.Path(tmp, 'card.html')
    src.write_text(html)
    subprocess.run([CHROME, '--headless=new', '--use-mock-keychain', '--no-first-run', '--hide-scrollbars',
                    f'--user-data-dir={tmp}/profile', '--force-device-scale-factor=1', '--window-size=1200,630',
                    '--virtual-time-budget=2000', f'--screenshot={DOCS / "media/og.png"}', src.as_uri()],
                   check=True, stderr=subprocess.DEVNULL)
print('wrote', DOCS / 'media/og.png')
