// Inline code in a chat reply is too short for a real grammar — `onBack`,
// `src/pages/tests/TestDetail.test.tsx`, `bg-[var(--card)]` and
// `vitest run … 35/35 passed` all arrive as one bare <code>. highlight.js
// guesses wrong on snippets this size and costs a relevance pass per span, so
// this tokenizer reads the shape instead: a whole path or command, a run of
// CSS utilities, or a JS-ish expression. Every token gets a role the stylesheet
// maps to the same inks the fenced blocks already use (see --syntax-* in
// styles/index.css); words that carry no role stay in the code's own colour.

export type InlineRole =
  | 'key'
  | 'str'
  | 'num'
  | 'fn'
  | 'var'
  | 'path'
  | 'cmd'
  | 'flag'
  | 'attr'
  | 'prop'
  | 'punc';

const KEYWORDS = new Set([
  // JS / TS
  'const', 'let', 'var', 'function', 'return', 'if', 'else', 'for', 'while',
  'switch', 'case', 'break', 'continue', 'import', 'export', 'from', 'default',
  'await', 'async', 'new', 'class', 'extends', 'this', 'typeof', 'instanceof',
  'throw', 'try', 'catch', 'finally', 'interface', 'type', 'enum', 'implements',
  'static', 'readonly', 'null', 'undefined', 'true', 'false', 'void', 'delete',
  // Go / Rust / Python / C-family
  'func', 'package', 'range', 'defer', 'chan', 'select', 'map', 'fn', 'impl',
  'pub', 'use', 'mod', 'mut', 'match', 'self', 'nil', 'def', 'elif', 'pass',
  'with', 'as', 'yield', 'raise', 'lambda', 'and', 'or', 'not', 'in', 'is',
  'struct', 'int', 'string', 'bool', 'float', 'double', 'public', 'private',
  'protected', 'final', 'namespace', 'using', 'include',
  // Kotlin / Swift — `do`, `some` and `any` read as English inside a
  // backticked phrase, so they stay out; the rest are unmistakable code words.
  'fun', 'val', 'when', 'object', 'companion', 'sealed', 'data', 'override',
  'open', 'init', 'deinit', 'suspend', 'lateinit', 'inout', 'mutating',
  'protocol', 'extension', 'guard', 'throws', 'rethrows', 'where',
  'lazy', 'weak', 'unowned', 'typealias', 'associatedtype',
  // Ruby (and Node's CommonJS `require`)
  'end', 'module', 'unless', 'until', 'elsif', 'begin', 'rescue', 'ensure',
  'then', 'require', 'require_relative', 'attr_reader', 'attr_accessor',
  'attr_writer', 'puts', 'each',
  // SQL — the lookup is exact-match, so both the uppercase form SQL is written
  // in and the lowercase one replies mix in are listed. Lowercase entries stay
  // to verbs and table words (`join`, `limit`, `insert`); a bare English word
  // (`on`, `by`) is left to the uppercase set.
  'SELECT', 'FROM', 'WHERE', 'JOIN', 'LEFT', 'RIGHT', 'INNER', 'OUTER', 'CROSS',
  'ON', 'USING', 'GROUP', 'ORDER', 'BY', 'HAVING', 'LIMIT', 'OFFSET', 'INSERT',
  'INTO', 'VALUES', 'UPDATE', 'SET', 'DELETE', 'CREATE', 'ALTER', 'DROP', 'TABLE',
  'INDEX', 'VIEW', 'PRIMARY', 'FOREIGN', 'REFERENCES', 'UNIQUE', 'DISTINCT',
  'NULL', 'NOT', 'AND', 'OR', 'AS', 'CASE', 'WHEN', 'THEN', 'ELSE', 'END',
  'ASC', 'DESC', 'RETURNING', 'TRANSACTION', 'COMMIT', 'ROLLBACK', 'EXPLAIN',
  'VARCHAR', 'INTEGER', 'TEXT', 'BOOLEAN', 'TIMESTAMP', 'DATE',
  'where', 'join', 'group', 'order', 'having', 'limit', 'offset',
  'insert', 'update', 'values', 'into', 'distinct', 'table', 'index', 'view',
  'asc', 'desc', 'returning', 'varchar', 'integer', 'boolean', 'timestamp',
]);

// A first word that names a runnable command, not a sentence. The list stays
// short and boring on purpose: a wrong entry colours prose (`make` is absent
// for that reason) while a missing one only leaves the snippet at its base ink.
const COMMANDS = new Set([
  'git', 'npm', 'pnpm', 'yarn', 'bun', 'npx', 'corepack', 'node', 'deno',
  'go', 'cargo', 'rustc', 'python', 'python3', 'pip', 'uv', 'pytest',
  'vitest', 'jest', 'tsc', 'vite', 'eslint', 'prettier', 'biome',
  'docker', 'kubectl', 'helm', 'terraform', 'ansible', 'curl', 'wget',
  'cd', 'ls', 'cat', 'head', 'tail', 'grep', 'rg', 'sed', 'awk', 'find',
  'rm', 'cp', 'mv', 'mkdir', 'touch', 'chmod', 'chown', 'echo', 'export',
  'sudo', 'brew', 'apt', 'apt-get', 'dnf', 'systemctl', 'ssh', 'scp',
  'rsync', 'tar', 'zip', 'unzip', 'gh', 'make', 'task', 'just', 'swift',
  'xcodebuild', 'psql', 'redis-cli', 'sqlite3',
]);

const FILE_EXT =
  /\.(?:tsx?|jsx?|mjs|cjs|json|jsonc|css|scss|sass|less|html?|mdx?|ya?ml|toml|ini|go|py|rb|rs|java|kt|kts|swift|h|cc|cpp|hpp|cs|php|sql|sh|bash|zsh|fish|ps1|xml|svg|txt|lock|gradle|mod|sum|proto|graphql|gql|vue|svelte|astro)$/i;

// A path segment: dotted names are allowed (`TestDetail.test.tsx`), a leading
// `~`/`./`/`../` too. Used both for a whole-snippet path and for one inside a
// command line.
const PATH_TAIL = /^(?:~|\.{1,2})?\/(?:[\w.@+-]+\/)*[\w.@+-]+/;
const PATH_SLASHED = /^(?:[\w.@+-]+\/)+[\w.@+-]+\/?/;
const FILENAME = new RegExp(
  String.raw`^[\w@+-]+(?:\.[\w-]+)*\.(?:tsx?|jsx?|mjs|cjs|json|jsonc|css|scss|sass|less|html?|mdx?|ya?ml|toml|ini|go|py|rb|rs|java|kt|kts|swift|h|cc|cpp|hpp|cs|php|sql|sh|bash|zsh|fish|ps1|xml|svg|txt|lock|gradle|mod|sum|proto|graphql|gql|vue|svelte|astro)\b`,
  'i',
);
const STRING = /^(?:'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"|`(?:[^`\\]|\\.)*`)/;
const NUMBER = /^\d+(?:\.\d+)?(?:px|em|rem|%|s|ms|vh|vw|fr|deg|ch|ex)?/;
const WORD = /^(?:--?[A-Za-z_][\w-]*|[A-Za-z_$@][\w$-]*)/;
const CSS_TOKEN = /^-?[a-z][a-z0-9-]*(?:\[[^\]\s]+\])?$/i;

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
}

function span(role: InlineRole, text: string): string {
  return `<span class="ic-${role}">${escapeHtml(text)}</span>`;
}

function isCommand(text: string): boolean {
  const trimmed = text.trim();
  if (/^\$\s/.test(trimmed)) return true;
  const parts = trimmed.split(/\s+/);
  return parts.length > 1 && COMMANDS.has(parts[0]);
}

function isPath(text: string): boolean {
  const trimmed = text.trim();
  if (!trimmed || /\s/.test(trimmed)) return false;
  if (/[(){}'"=<>|&;,]/.test(trimmed)) return false;
  if (trimmed.includes('/')) return PATH_TAIL.test(trimmed) || PATH_SLASHED.test(trimmed);
  return FILE_EXT.test(trimmed) && /^[\w.@+-]+$/.test(trimmed);
}

// `flex items-center gap-[12px]` / `bg-[var(--card)]`: every whitespace-separated
// token is a utility, and at least one carries the hyphen or arbitrary-value
// bracket that tells it apart from a sentence in backticks.
function isCssUtilities(text: string): boolean {
  const tokens = text.trim().split(/\s+/);
  if (!tokens.length) return false;
  return (
    tokens.every((t) => CSS_TOKEN.test(t)) &&
    tokens.some((t) => t.includes('-') || t.includes('['))
  );
}

function wordRole(
  word: string,
  before: string,
  after: string,
  command: boolean,
): InlineRole | null {
  if (command && /^--?[A-Za-z]/.test(word)) return 'flag';
  if (word.startsWith('--')) return 'var';
  if (/^-[A-Za-z]/.test(word)) return 'flag';
  if (word === 'var' && /^\s*\(/.test(after)) return 'var';
  if (KEYWORDS.has(word)) return 'key';
  if (/^\s*\(/.test(after)) return 'fn';
  if (before.endsWith('.')) return 'prop';
  // A bare identifier in backticks (`onBack`, `PageNav`, `MSG91_AUTH_KEY`) is
  // the common case a reply asks the reader to notice; prose words stay plain.
  if (/[a-z][A-Z]|_/.test(word) || /^[A-Z][a-z]/.test(word)) return 'prop';
  return null;
}

function tokenize(text: string, command: boolean): string {
  let out = '';
  let i = 0;
  let firstWord = command;

  while (i < text.length) {
    const rest = text.slice(i);

    const space = /^\s+/.exec(rest);
    if (space) {
      out += escapeHtml(space[0]);
      i += space[0].length;
      continue;
    }

    const str = STRING.exec(rest);
    if (str) {
      out += span('str', str[0]);
      i += str[0].length;
      continue;
    }

    const path = PATH_TAIL.exec(rest) ?? PATH_SLASHED.exec(rest);
    // `35/35` is a score, not a path: a real path always carries a name.
    if (path && /[A-Za-z_]/.test(path[0])) {
      out += span('path', path[0]);
      i += path[0].length;
      continue;
    }

    const file = FILENAME.exec(rest);
    if (file) {
      out += span('path', file[0]);
      i += file[0].length;
      continue;
    }

    const num = NUMBER.exec(rest);
    if (num) {
      out += span('num', num[0]);
      i += num[0].length;
      continue;
    }

    const word = WORD.exec(rest);
    if (word) {
      const before = text.slice(0, i).replace(/\s+$/, '');
      const after = rest.slice(word[0].length);
      let role: InlineRole | null;
      // A command line's first real token is its executable; the `$` prompt
      // itself keeps the base ink and leaves the flag set for the next word.
      if (firstWord && word[0] !== '$') {
        role = 'cmd';
        firstWord = false;
      } else if (firstWord) {
        role = null;
      } else {
        role = wordRole(word[0], before, after, command);
      }
      out += role ? span(role, word[0]) : escapeHtml(word[0]);
      i += word[0].length;
      continue;
    }

    out += span('punc', text[i]);
    i += 1;
  }

  return out;
}

// `bg-[var(--card)]`: the utility prefix reads as an attribute, the brackets as
// punctuation, and the arbitrary value is tokenized like a miniature expression.
function highlightCss(text: string): string {
  return text
    .split(/(\s+)/)
    .map((part) => {
      if (!part) return '';
      if (/^\s+$/.test(part)) return part;

      const arbitrary = /^([a-z][\w-]*?)(\[)([^\]]+)(\])$/i.exec(part);
      if (arbitrary) {
        return (
          span('attr', arbitrary[1]) +
          span('punc', arbitrary[2]) +
          tokenize(arbitrary[3], false) +
          span('punc', arbitrary[4])
        );
      }
      return span('attr', part);
    })
    .join('');
}

/**
 * Renders one inline-code span as escaped HTML with role-classed tokens.
 * The output is fed straight into marked's codespan renderer and then through
 * DOMPurify, so it only ever contains text plus `<span class="ic-…">`.
 */
export function highlightInlineCode(raw: string): string {
  if (!raw) return '';
  if (isPath(raw)) return span('path', raw);
  if (isCommand(raw)) return tokenize(raw, true);
  if (isCssUtilities(raw)) return highlightCss(raw);
  return tokenize(raw, false);
}
