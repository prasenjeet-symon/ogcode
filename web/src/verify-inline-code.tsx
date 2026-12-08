import { render } from 'solid-js/web';
import MarkdownContent from './components/markdown-content';
import './styles/index.css';

// Mirrors the shapes a chat reply actually produces: bare identifiers, file
// names and paths, CSS utilities with arbitrary values, a JS expression, and
// command lines. The last fenced block is the control — inline code should sit
// in the same colour system as highlight.js, not a separate one.
const sample = `Refined the Test & Quiz detail/review screens for consistency and visual polish:

- Consistent back navigation & breadcrumbs (\`PageNav.tsx\`, \`TestDetail.tsx\`):
  - Added an optional \`onBack\` callback prop to \`PageNav\` so in-page sub-views can reuse the same back pill.
  - Replaced the ad-hoc \`SEE ALL TESTS\` button in \`ResultsView\` and \`BackLink\` in \`ReviewView\` with \`PageNav\` (\`Portal > Tests & Quizzes > {test.title} / Questions & Solutions\`).
- Test overview & stats card (\`TestDetail.tsx\`):
  - Removed the double-nested \`RuledList\` card box (\`bg-[var(--card)]\` + extra shadow inside \`Card\`).
  - Added \`flex items-center justify-between gap-[12px] py-[10px]\` to each \`RuledRow\` so labels (\`Time taken\`, \`Accuracy\`, \`Marks\`, \`Speed rank\`) and \`tabular-nums\` values sit cleanly on opposite sides.
- Test update (\`TestDetail.test.tsx\`):
  - Scoped the credential PDF download anchor assertion to \`anchors.filter((a) => a.download !== '')\`.

Verified with \`vitest run src/pages/tests/TestDetail.test.tsx\` (35/35 passed) and \`pnpm --dir adhay-platform/web --filter @adhayay/student-web build\` (\`tsc -b && vite build\`, exit code 0).
Language checks: \`val count = items.size\` (Kotlin), \`guard let url = raw else { return }\` (Swift), \`items.each { |item| puts item }\` (Ruby), \`SELECT id FROM users WHERE active = true\` (SQL).

\`\`\`tsx
const download = anchors.filter((a) => a.download !== '');
\`\`\``;

const light = new URLSearchParams(location.search).get('theme') === 'light';
if (light) {
  document.documentElement.dataset.theme = 'light';
  document.documentElement.style.colorScheme = 'light';
}

render(
  () => (
    <div class="min-h-dvh bg-[color:var(--bg-base)] flex justify-center">
      <div class="w-full max-w-[46rem] px-6 py-10">
        <div class="mb-6 text-meta font-medium text-[color:var(--text-muted)]">
          Inline code — {light ? 'light' : 'dark'} theme
        </div>
        <MarkdownContent text={sample} />
      </div>
    </div>
  ),
  document.getElementById('root')!,
);
