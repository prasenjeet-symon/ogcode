// Fixtures for the ask_user verification page (vite.ask-user-verify.config.ts
// aliases ../context/session to ask-user-session-mock.ts, which reads the
// pending batches from here). Shapes mirror what the loop writes: the pending
// batch as the server queues it, and the answered one as the tool part it left
// behind — questions/answers/visible in `metadata`, the same batch in `input`.
import type { MessageWithParts, PendingQuestionAPI, QuestionAPI } from '../api/client';

const storageQuestion: QuestionAPI = {
  header: 'Storage',
  question:
    'Where should the new audit log live — Postgres alongside the app, or object storage for cheap long-term retention?',
  options: [
    { label: 'Postgres', description: 'Same database as the app: queryable at once, costs more as it grows.' },
    { label: 'Object storage', description: 'Parquet files, queryable through Athena; cheapest past a terabyte.' },
  ],
};

const exporterQuestions: QuestionAPI[] = [
  {
    id: 'target',
    header: 'Target',
    question: 'Which store should the exporter write to?',
    options: [{ label: 'Postgres' }, { label: 'Object storage' }],
  },
  {
    id: 'bucket',
    header: 'Bucket',
    question: 'Which bucket should it write into?',
    options: [{ label: 'ogcode-audit-prod' }, { label: 'Create a new one' }],
    showWhen: { question: 'target', options: ['Object storage'] },
  },
  {
    id: 'retain',
    header: 'Retention',
    question: 'How long must a record stay queryable after it is written?',
    options: [{ label: '30 days' }, { label: '1 year' }, { label: '7 years' }],
    multiSelect: true,
  },
];

/** A batch waiting on this session: one question, two suggestions, freeform. */
export const pendingSingle: PendingQuestionAPI = {
  questionId: 'q-pending-single',
  sessionId: 'verify-session',
  callId: 'call-pending-single',
  questions: [storageQuestion],
};

/** A one-question batch mirrored from a teammate, shown when no row holds it. */
export const pendingTeammate: PendingQuestionAPI = {
  questionId: 'q-pending-teammate',
  sessionId: 'verify-session',
  ownerSessionId: 'teammate-session',
  teammate: 'audit-worker',
  questions: [
    {
      header: 'Scope',
      question: 'Should the audit cover only server-side capture() calls, or the browser SDK too?',
      options: [{ label: 'Server only' }, { label: 'Both' }],
    },
  ],
};

/** Three screens where the middle one branches on the first answer. */
export const pendingBranch: PendingQuestionAPI = {
  questionId: 'q-pending-branch',
  sessionId: 'verify-session',
  callId: 'call-pending-branch',
  questions: exporterQuestions,
};

const at = Date.now() - 90_000;

function pendingPart(callId: string, title: string, questions: QuestionAPI[]) {
  return {
    info: {
      id: `msg-${callId}`,
      sessionId: 'verify-session',
      role: 'assistant' as const,
      finish: 'tool-calls',
      model: 'claude-opus-4-5',
      createdAt: at,
    },
    parts: [
      {
        id: `part-${callId}`,
        messageId: `msg-${callId}`,
        sessionId: 'verify-session',
        type: 'tool' as const,
        createdAt: at,
        updatedAt: at,
        data: {
          tool: 'ask_user',
          callId,
          state: {
            status: 'running' as const,
            title,
            input: { questions },
            time: { start: at },
          },
        },
      },
    ],
  } satisfies MessageWithParts;
}

/** The part still blocked on the pending single-question batch (callId matches). */
export const pendingSinglePart = pendingPart('call-pending-single', 'Storage', [storageQuestion]);

/** The part blocked on the three-screen branching batch. */
export const pendingBranchPart = pendingPart('call-pending-branch', 'Target', exporterQuestions);

function answeredPart(callId: string, title: string, questions: QuestionAPI[], answers: unknown[], visible: boolean[]) {
  return {
    info: {
      id: `msg-${callId}`,
      sessionId: 'verify-session',
      role: 'assistant' as const,
      finish: 'tool-calls',
      model: 'claude-opus-4-5',
      createdAt: at,
    },
    parts: [
      {
        id: `part-${callId}`,
        messageId: `msg-${callId}`,
        sessionId: 'verify-session',
        type: 'tool' as const,
        createdAt: at,
        updatedAt: at + 9_000,
        data: {
          tool: 'ask_user',
          callId,
          state: {
            status: 'completed' as const,
            title,
            input: { questions },
            output: `The user answered:\n\n${questions
              .map((q, i) => `### ${q.header ?? `Question ${i + 1}`}\n${q.question}\n${JSON.stringify(answers[i])}`)
              .join('\n\n')}`,
            metadata: {
              askUserQuestions: questions,
              askUserAnswers: answers,
              askUserVisible: visible,
            },
            time: { start: at, end: at + 9_000 },
          },
        },
      },
    ],
  } satisfies MessageWithParts;
}

/** Answered: one screen, one option picked, no typed text. */
export const answeredSingle = answeredPart('call-answered-single', 'Storage', [storageQuestion], [
  { selected: ['Object storage'] },
], [true]);

/** Answered: three screens, one skipped by the branch, one typed answer. */
export const answeredBranch = answeredPart(
  'call-answered-branch',
  'Target',
  exporterQuestions,
  [
    { selected: ['Object storage'] },
    { selected: ['Create a new one'], text: 'Name it ogcode-audit-2026 so the lifecycle rule can find it.' },
    { selected: [] },
  ],
  [true, true, false],
);

/** Answered by an older server: no metadata, so only the plain row renders. */
export const answeredLegacy = answeredPart('call-answered-legacy', 'Storage', [storageQuestion], [
  { selected: ['Postgres'] },
], [true]);
delete (answeredLegacy.parts[0].data.state as Record<string, unknown>).metadata;
