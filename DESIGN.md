# Ogcode design guide

For anyone, person or agent, changing what the public sees: the homepage, the blog, the docs site and the GitHub README. Read [The idea](#the-idea), [Hard rules](#hard-rules) and [Before you finish](#before-you-finish) every time. Use the rest as reference.

The CSS is the source of truth. If this file and the code disagree, trust the code and correct this file in the same change.

**Covered here:** `docs/index.html`, `blog/`, `docs-site/`, `README.md`, the share card, the blog covers and the LinkedIn kit.

**Not covered:** the app in `web/` has its own compact design system with its own fonts (Geist) and tokens. `docs/ogx/` and `browser-extension/` keep their own looks. Don't carry this design into them, or theirs into here, unless asked.

## The idea

The logo is one looped stroke. So every picture on the site is drawn with **one thick orange cord** that passes over and under itself, and everything else stays quiet.

The cord always means something:

| You draw | It means |
| :-- | :-- |
| An orange cord | What ogcode does |
| A grey-green cord (`--lichen`) | The other agent, or most agents |
| A cord's length | A quantity, to scale |
| A loop | One recalled note, or one look at the map |
| A ring at the end (`.eye`) | The start or finish of a task |
| Drawing speed | Time taken |

If a drawing only decorates, leave it out. If it is a sketch and not a measurement, say so beside it, as the memory figure does.

## Hard rules

1. **Orange is the cord, or the thing to press.** Underlines, list dots, chart bars for ogcode and the loop beside the current docs page count as short lengths of cord. A heading, a paragraph or a panel doesn't. The exceptions are the closing band and one kind of blog cover (`bright`), which are orange edge to edge.
2. **Don't set page text in orange.** On white it measures 3.1 : 1. Links stay ink-coloured and wear an orange underline. Only a chart on a dark ground may print ogcode's own value in orange.
3. **Text on orange is ink, not white.** Ink (#111111) measures 6.2 : 1 on the cord and white only 3.1 : 1. White is for the logo mark only.
4. **`.deep` and `.bright` are grounds, not adjectives.** They repaint the element's background and swap every colour token inside it. Use them on a whole section or band. Never reuse the names for anything else: `<p class="deep">` turns a link into a dark bar.
5. **Use the tokens, not hex values,** in page CSS. That is what makes the dark sections and the docs dark theme work.
6. **Keep shared files identical.** See [Files that must match](#files-that-must-match).
7. **Every claim has a source.** See [Claims and numbers](#claims-and-numbers).
8. **Nothing loads from another domain** for looks: no font CDNs, icon fonts, animation libraries or hosted images. The blog runs no script except its comments.

## Where things live

| What | File |
| :-- | :-- |
| Homepage: markup, styles, script and icons | `docs/index.html` (one hand-edited file) |
| Shared tokens, type, buttons, nav, closing band, footer | `cord.css` |
| Shared article text: headings, code, tables, quotes | `prose.css` |
| Blog index and post page | `blog/src/styles/index.css` (`bi-`), `post.css` (`bp-`), `blog.css` (both) |
| Docs dark theme, reading layout, landing page, search | `docs-site/src/styles/docs.css` (`ds-`, `docs-`) |
| Docs page icons | `docs-site/src/lib/icons.ts` |
| Docs sidebar, pager and landing page order | `docs-site/src/lib/nav.ts` |
| Comment box colours | `blog/public/giscus-theme.css` (literal values, because it loads in a frame) |
| Fonts | `docs/fonts/` |
| Drawing scripts | `docs-site/scripts/` |

`docs/blog/` and `docs/docs/` are build output. Never edit them. Everything else in `docs/` is served publicly as it is, so don't leave notes in there.

A push to `main` that touches `docs/`, `blog/` or `docs-site/` **publishes the site**.

### Files that must match

Each pair is the same file kept in two places. Change one, then copy it to the other:

- `cord.css` and `prose.css` in `blog/src/styles/` and `docs-site/src/styles/`
- `Nav.astro`, `Footer.astro` and `CtaSlab.astro` in `blog/src/components/` and `docs-site/src/components/`

The homepage carries its own copy of the tokens, buttons, nav and footer inside `docs/index.html`. A change to any of those has to be made there by hand too.

```bash
for f in styles/cord.css styles/prose.css components/Nav.astro components/Footer.astro components/CtaSlab.astro; do cmp blog/src/$f docs-site/src/$f; done
```

No output means they match.

## Colour

The page is pure white. Very light grey bands (`--band`, full bleed) divide selected sections; the closing band is logo orange edge to edge. `--mist`/`--spruce` keep their old names but now name white and ink, so existing markup keeps resolving.

| Token | Use | White page (default) | Grey band (`.deep`) | Closing band (`.bright`) |
| :-- | :-- | :-- | :-- | :-- |
| `--ground` | Background | `#ffffff` | `#f5f5f4` | `#ff5e1f` |
| `--raise` | Panels, paper in drawings | `#ffffff` | `#ffffff` | `#ffffff` |
| `--band` | Code blocks, tags, author card, section bands | `#f5f5f4` | `#f5f5f4` | `#f5f5f4` |
| `--ink` | Headings, main text, outlines | `#111111` | `#111111` | `#111111` |
| `--ink-2` | Supporting text | `#555555` | `#555555` | `#261109` |
| `--lichen` | The quiet cord and bars. Never text | `#9a9a9a` | `#9a9a9a` | `#9a9a9a` |
| `--line` | Rules | `rgba(17,17,17,.14)` | `rgba(17,17,17,.14)` | `rgba(17,17,17,.35)` |
| `--cord` | The cord and main buttons | `#ff5e1f` | `#ff5e1f` | `#ff5e1f` |

Measured contrast (WCAG AA: 4.5 : 1 for normal text, 3 : 1 for large):

| Pair | Ratio | Fine for |
| :-- | --: | :-- |
| `--ink` on white / on band | 18.9 / 17.3 | Anything |
| `--ink-2` on white / on band | 7.5 / 6.8 | Anything |
| Ink on orange | 6.2 | Buttons and the closing band |
| Ink-2 (`#261109`) on orange | 5.9 | The closing band's lead |
| White on orange | 3.1 | The logo mark only |
| Orange on white / on band | 3.1 / 2.8 | Thick strokes / thick strokes |
| `--lichen` on white / on band | 2.8 / 2.6 | Shapes that also have a written label |

Code token colours on the band (`--band`): keyword `#0b6b55` 5.9, string `#8c4a00` 6.2, function/link `#1f5291` 7.2, constant `#8a2f63` 7.2, comment `#48645d` 5.6 on the slightly darker inset grey, deleted `#a33a0a` 6.1. All pass AA for normal text.

The site doesn't follow the visitor's system theme. Only the docs have a dark theme, and only through its toggle (`data-theme="dark"` on `<html>`): near-black charcoal (`--ground #111111`, `--raise`/`--band #1c1c1c`, white ink, `#c8c8c8` for `--ink-2`).

Don't add a fourth colour. If something needs to stand apart, change its ground or its weight.

## Type

The **Go typefaces**, because ogcode is one Go binary. `--font` is for everything and `--mono` is for real code, commands and paths only. Don't use mono for labels or numbers. (The homepage alone uses EB Garamond for headlines and Inter for text; its tokens match this table.)

| Element | Size | Line height | Letter spacing |
| :-- | :-- | :-- | :-- |
| `h1` on the homepage | `clamp(3.05rem, 7.45vw, 6.05rem)` | .98 | -.055em |
| `h1` elsewhere | `clamp(2.8rem, 5.9vw, 5rem)` or smaller | .98 to 1.02 | -.055em to -.05em |
| `h2` | `clamp(2.35rem, 4.7vw, 4rem)` | 1.02 | -.05em |
| `h3` | `1.42rem` | 1.2 | -.03em |
| `.lead` | `clamp(1.12rem, 1.55vw, 1.32rem)` | 1.5 | normal |
| Body | 17px (16.5px on phones) | 1.6 | normal |
| Article text | 18px (17.5px on phones) | 1.68 | normal |
| `.small` | 15px | 1.55 | normal |

- Weights are 400, 500 and 700. There is no 600.
- 14px is the smallest size for words.
- The fonts have no `↗ ⌘ ✓ ✗ ▸ ▾ ₹`. Draw those as an SVG or choose another word. A missing letter silently falls back to another font.

## Layout

- `.frame` is the page width: 1240px at most, with `--gutter` at the sides.
- `.sec` is a section, with `--gap-sec` above and below. Grounds alternate to mark a new subject. When two neighbours share a ground, the space between them is enough.
- Text is left aligned. The homepage headline is the one centred line.
- A homepage section usually opens with its `h2` beside a `.lead` (`.split`), then one figure, then its points. Don't put a small label above the heading.
- Prefer rules and space to boxes. Lists of points are open columns (`.trio`, `.quad`, `.can`) or ruled rows, never a grid of identical cards.
- Corners say what a thing is: 99px for anything pressed and for tags, 22px for code and images, 30px for large panels.
- No drop shadows and no gradients.

Breakpoints:

| Width | What changes |
| :-- | :-- |
| 1081 to 1240px | Menu spacing tightens |
| 1080px and below | Menu becomes the burger |
| 860px and below | Two columns become one |
| 680px and below | Phone: compact figures replace the wide ones |

The blog index also changes at 980px and 620px, to suit its rows.

## Parts

| Part | Class | Notes |
| :-- | :-- | :-- |
| Main button | `.btn .btn-cord` | One per view, besides Install in the nav (`.btn-s`) |
| Button on orange | `.btn .btn-ink` | Closing band only |
| Text link | `.link` | Orange underline, 3px. No arrow |
| Tabs | `.install-tab`, `.pill-tab` | The chosen tab is underlined by a length of cord |
| Figure key | `.key`, `.key.ours` | A short length of cord, then words |
| Feature icon | `.ico` (60px), `.ico-s` (44px) | 48 grid |
| Interface icon | `.ui` (20px) | 24 grid, 2.2 stroke, no orange |

Every control needs a visible `:focus-visible` ring. Buttons and menu items need at least 44px to tap on a phone. Underline only words, never a whole card.

## Drawing with the cord

### Icons

- 48 by 48 grid, round caps and joins, stroke 3.2, no fills.
- The subject is ink. One path, two at most, has `class="a"`, and that is the cord. It does the work: it is the line being edited, the tick after the command, the lead on the plug.
- Draw the idea, not the category. A generic cog, spark, robot or brain is wrong here.
- Homepage: add `<symbol id="i-name" viewBox="0 0 48 48">` to the sprite at the top of the page, then `<svg class="ico" aria-hidden="true"><use href="#i-name"/></svg>`.
- Docs: add an entry to `icons.ts`, keyed by the page's slug.

### Figures

`docs-site/scripts/cordlib.py` has the geometry. `Cord` is a line you address by distance along it, and `bridges()` makes it go over and under in turn at each crossing.

- A crossing is a short patch: the ground colour (`.gap`) first, then the cord on top. So the gap must match whatever is behind it. On a panel that is `--raise`, not `--ground`.
- Lengths that stand for numbers are solved by the script. Never stretch one by eye.
- Draw two versions, wide and compact. Don't shrink the wide one to fit a phone.
- Keep labels as real text in the page where you can, so they can be read, selected and translated.
- Give a meaningful drawing a text alternative. Give decoration `aria-hidden="true"`.

### The scripts

Run them from the repository root. Each one explains itself at the top of its file.

| Script | Draws | Run it when |
| :-- | :-- | :-- |
| `homepage-cords.py` | The three homepage figures, between the `<!-- cords:NAME -->` markers | A benchmark number or figure changes |
| `og-card.py` | `docs/media/og.png`, the share card. Needs Chrome | The headline or the race changes |
| `readme-art.py` | `assets/readme/*.svg`. Needs `fonttools` and `brotli` | The headline, a figure or a shared icon changes |
| `linkedin-art.py` | `assets/linkedin/`: logo, covers, post images and carousel. Needs Chrome | The headline, a figure or a benchmark number changes |
| `blog-covers.py [post]` | `blog/public/media/covers/*.svg` | A post is added |

Run `homepage-cords.py` first: the next three read the finished homepage. Never edit what a script writes, because the next run replaces it.

### Motion

- Motion shows time or cause, never mood. The race draws at one second per minute of real work.
- It plays once. No loops, parallax, or sections that fade in as you scroll.
- The finished picture is the normal state and the animation starts from there, so it is still right where animation never runs.
- `prefers-reduced-motion` shows the finished picture.
- Hover changes colour or an underline in about 0.2s. Nothing lifts, grows or glows.

## Writing

- Plain words, sentence case, short sentences. Say what it does for the reader before how it works.
- Headings are statements a person might say: "It never loses the thread", not "Memory management".
- "Ogcode" in a sentence. "ogcode" for the command, the logo and beside "opencode" in comparisons.
- No em dashes, no arrows on links, no all-caps labels, no middle dots between items, no single coloured word in a heading.
- A button says what happens: "Copy", "Install", "Run it again".
- The homepage headline and the sentence under it belong to the owner. Don't reword them unless asked.

## Claims and numbers

- Every number comes from something that can be run again. The comparison with opencode comes from `benchmark/examples/ollama-quant-policy/report.md`.
- State the conditions nearby: the task, the model, the versions, the date and how many runs.
- Both agents solved every run, so never claim Ogcode is more accurate.
- Privacy wording must match `docs-site/src/content/docs/privacy.md`. Don't say nothing leaves the machine.

When the benchmark changes, update all of these together:

1. `OG_TOKENS` and `OC_TOKENS` in `homepage-cords.py`
2. In `docs/index.html`: the lead, `--og-s` and `--oc-s`, the race key, the benchmark table with its caption and notes, and the line under the monorepo section
3. `README.md`: the table, the paragraph under it and the banner's alt text
4. `assets/linkedin/page-text.md`: the About text, the posts and the image descriptions
5. Then run `homepage-cords.py`, `og-card.py`, `readme-art.py` and `linkedin-art.py`, in that order

```bash
grep -nE '1\.02M|2\.80M|173\.3|298\.4|44%|42%|63%|67%|60%' docs/index.html README.md
```

## How to

**Add a homepage section.** Copy the shape of a neighbour: `<section class="sec" id="name" aria-labelledby="name-title">`, then `.frame`, `.split`, a figure and the points. Choose the ground so it alternates. If it belongs in the menu, add it to the homepage nav, its phone sheet and its footer, and to both `Nav.astro` and `Footer.astro`. Then check the menu still fits at 1090px.

**Add a blog post.** Add `blog/src/content/posts/<slug>.md`. Add a function named after it to `blog-covers.py` (dashes become underscores), choose a ground (`band`, `deep`, `bright` or `raise`) and run the script with the slug. Set `hero: "/blog/media/covers/<slug>.svg"` and a `heroAlt` that describes the picture. Keep the important part between y = 45 and y = 315, because post pages crop the cover.

**Add a chart to a post.** Draw it on a 960-unit canvas with its own dark ground, and wrap it in `<figure class="bp-chart"><div class="bp-chart-pan" tabindex="0">`. Phones then scroll it at full size.

**Add a docs page.** Add the file in `docs-site/src/content/docs/`, its entry in `nav.ts` and its icon in `icons.ts`. A page that is missing from `nav.ts` can't be found from the sidebar.

**Change the README.** GitHub drops page styles and won't load fonts inside images, so `readme-art.py` turns lettering into outlines and gives each panel its own background. Keep the text as Markdown. Keep the heading "Remote deployment and security", because the docs link to it.

## Before you finish

Preview the homepage, the blog and the docs:

```bash
python3 -m http.server 4456 --directory docs
```

```bash
npm run dev --prefix blog -- --port 4323
```

```bash
npm run dev --prefix docs-site -- --port 4324
```

The homepage loads real analytics even on localhost. Block `e.ogcode.in` while testing so your visits aren't counted.

Then look at the page, not only the code:

- [ ] 1440, 1090, 820, 390 and 320px wide: nothing overflows, overlaps or gets cut off
- [ ] Docs pages in light and dark
- [ ] Reduced motion shows finished figures
- [ ] Tab through it: every control shows a focus ring, in a sensible order
- [ ] Text contrast is at least 4.5 : 1, or 3 : 1 for large text (check body, supporting text, code tokens, the closing band and the docs dark theme)
- [ ] No console errors, missing files or dead `#links`
- [ ] Matching files still match, and the right scripts were run
- [ ] `npm run build` passes in `blog/` and `docs-site/` if you touched them
- [ ] Orange appears only on the cord and on things to press
