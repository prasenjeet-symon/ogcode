// Unit tests for lib/board-posts.ts. The web package has no test runner, so
// this runs on Node's built-in one (type stripping, Node >= 22.18):
//
//   cd web && node --test src/lib/board-posts.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  ALL_TOPICS,
  MAX_POST_BYTES,
  MAX_TOPIC_LEN,
  composeTargets,
  draftProblem,
  filterPosts,
  isBareReceipt,
  formatPostAge,
  mergePosts,
  normalizeTopic,
  postFromEvent,
  postRoute,
  topicChips,
} from './board-posts.ts';

const post = (seq, topic = 'general', over = {}) => ({
  seq,
  id: `p${seq}`,
  topic,
  from: 'api-worker',
  text: `post ${seq}`,
  createdAt: '2026-11-27T10:00:00Z',
  ...over,
});

test('normalizeTopic mirrors the server rules', () => {
  assert.equal(normalizeTopic(''), 'general');
  assert.equal(normalizeTopic('   '), 'general');
  assert.equal(normalizeTopic('Contract'), 'contract');
  assert.equal(normalizeTopic('API  Contract!!'), 'api-contract');
  assert.equal(normalizeTopic('--hand_off--'), 'hand_off');
  assert.equal(normalizeTopic('???'), 'general');
  const long = normalizeTopic('a'.repeat(80));
  assert.equal(long.length, MAX_TOPIC_LEN);
  // A cut that lands on a separator must not leave a trailing '-'.
  assert.equal(normalizeTopic('a'.repeat(MAX_TOPIC_LEN - 1) + ' b'), 'a'.repeat(MAX_TOPIC_LEN - 1));
});

// Cross-checked against internal/board.NormalizeTopic: the expected values below
// were produced by running the Go function itself on each input. The state
// machine is NOT "collapse every run to one dash": a literal '-' is kept as
// typed and cancels the dash its neighbouring separator run would have written.
test('normalizeTopic matches Go NormalizeTopic on the dash/space edge cases', () => {
  const cases = {
    'build - api': 'build--api',
    'a  b': 'a-b',
    '--a--': 'a',
    'A_B': 'a_b',
    'a--b': 'a--b',
    'a - - b': 'a---b',
    'a- b': 'a--b',
    'a -b': 'a-b',
    'a_-_b': 'a_-_b',
    '  a - b  ': 'a--b',
    '-a': 'a',
    'a-': 'a',
    'x\ty\nz': 'x-y-z',
    'h\u00e9llo w\u00f6rld': 'h-llo-w-rld',
    '\u65e5\u672c': 'general',
    // U+0130 lower-cases to a plain 'i' in Go, to two code points in JS.
    '\u0130x': 'ix',
    // A 30-char run, a literal dash, a space, then more: the cut and the trim agree.
    ['a'.repeat(30) + '- b']: 'a'.repeat(30),
    ['a-' + 'b'.repeat(40)]: 'a-' + 'b'.repeat(30),
  };
  for (const [input, want] of Object.entries(cases)) {
    assert.equal(normalizeTopic(input), want, JSON.stringify(input));
  }
});

test('draftProblem refuses empty and oversized drafts', () => {
  assert.notEqual(draftProblem('  \n '), '');
  assert.equal(draftProblem('ship it'), '');
  assert.equal(draftProblem('x'.repeat(MAX_POST_BYTES)), '');
  assert.notEqual(draftProblem('x'.repeat(MAX_POST_BYTES + 1)), '');
  // Bytes, not characters: 2-byte characters hit the cap at half the length.
  assert.notEqual(draftProblem('é'.repeat(MAX_POST_BYTES / 2 + 1)), '');
});

test('postFromEvent takes a bare post or a {post} wrapper, nothing else', () => {
  assert.equal(postFromEvent(post(3)).seq, 3);
  assert.equal(postFromEvent({ post: post(4), delivery: 'x' }).seq, 4);
  assert.equal(postFromEvent(null), null);
  assert.equal(postFromEvent({ seq: 0, from: 'a', text: 't', topic: 'g' }), null);
  assert.equal(postFromEvent({ hello: 'world' }), null);
});

test('mergePosts dedupes on seq, sorts, and caps to the newest', () => {
  const a = mergePosts([], [post(2), post(1)]);
  assert.deepEqual(a.map((p) => p.seq), [1, 2]);
  // The live event and the refetch that follows it are one row.
  const b = mergePosts(a, post(2));
  assert.equal(b, a, 'unchanged merge returns the same array');
  const c = mergePosts(a, post(2, 'general', { text: 'edited' }));
  assert.equal(c.length, 2);
  assert.equal(c[1].text, 'edited');
  const d = mergePosts([], [post(1), post(2), post(3), post(4)], 3);
  assert.deepEqual(d.map((p) => p.seq), [2, 3, 4]);
  assert.equal(mergePosts(a, []), a);
});

test('topicChips: busiest first, ties alphabetical', () => {
  const posts = [post(1, 'review'), post(2, 'contract'), post(3, 'contract'), post(4, 'build'), post(5, 'review')];
  assert.deepEqual(topicChips(posts), [
    { topic: 'contract', count: 2 },
    { topic: 'review', count: 2 },
    { topic: 'build', count: 1 },
  ]);
  assert.deepEqual(topicChips([]), []);
});

test('filterPosts: all shows everything, a topic narrows and keeps order', () => {
  const posts = [post(1, 'a'), post(2, 'b'), post(3, 'a')];
  assert.equal(filterPosts(posts, ALL_TOPICS), posts);
  assert.equal(filterPosts(posts, ''), posts);
  assert.deepEqual(filterPosts(posts, 'a').map((p) => p.seq), [1, 3]);
  assert.deepEqual(filterPosts(posts, 'zzz'), []);
});

test('postRoute: no recipient is everyone', () => {
  assert.deepEqual(postRoute(post(1)), { from: 'api-worker', to: 'everyone' });
  assert.deepEqual(postRoute(post(1, 'g', { to: 'ui-worker' })), { from: 'api-worker', to: 'ui-worker' });
});

test('composeTargets: live agents only, running first, no user row', () => {
  const h = (handle, status) => ({ id: handle, handle, status, createdAt: '', updatedAt: '' });
  const got = composeTargets([
    h('zed', 'idle'),
    h('user', 'running'),
    h('done-one', 'done'),
    h('beta', 'running'),
    h('alpha', 'idle'),
    h('gone', 'stopped'),
    h('old', 'stale'),
  ]);
  assert.deepEqual(got, ['beta', 'alpha', 'zed']);
});

test('formatPostAge', () => {
  const t = Date.parse('2026-11-27T10:00:00Z');
  assert.equal(formatPostAge('2026-11-27T10:00:00Z', t + 20_000), 'just now');
  assert.equal(formatPostAge('2026-11-27T10:00:00Z', t + 5 * 60_000), '5m ago');
  assert.equal(formatPostAge('2026-11-27T10:00:00Z', t + 3 * 3_600_000), '3h ago');
  assert.equal(formatPostAge('2026-11-27T10:00:00Z', t - 60_000), 'just now');
  assert.equal(formatPostAge('garbage', t), '');
});

test('apiErrorText unwraps the API error prefix', async () => {
  const { apiErrorText } = await import('./board-posts.ts');
  assert.equal(apiErrorText(new Error('API error 400: text is empty\n')), 'text is empty');
  assert.equal(apiErrorText(new Error('boom')), 'boom');
  assert.equal(apiErrorText(new Error('API error 503: ')), 'request failed');
  assert.equal(apiErrorText('plain'), 'plain');
});

test('isBareReceipt: only a display-only message made solely of agent parts', () => {
  const agent = { type: 'agent' };
  const text = { type: 'text' };
  assert.equal(isBareReceipt(true, [agent]), true);
  assert.equal(isBareReceipt(true, [agent, agent]), true);
  // Guidance the user typed mid-turn keeps its bubble and its label.
  assert.equal(isBareReceipt(true, [text]), false);
  assert.equal(isBareReceipt(true, [agent, text]), false);
  // An ordinary message is never a receipt, whatever it holds.
  assert.equal(isBareReceipt(false, [agent]), false);
  assert.equal(isBareReceipt(undefined, [agent]), false);
  // A message whose parts have not arrived yet is not decided as a receipt.
  assert.equal(isBareReceipt(true, []), false);
});
