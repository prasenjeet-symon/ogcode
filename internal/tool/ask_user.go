package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/question"
)

// AskUserFunc puts a batch of questions in front of the user and blocks until
// they answer. Implemented by agent.LoopRunner.AskUser and wired in from
// server.go to avoid the tool→agent import cycle. callID names the tool call
// that raised the batch, so the transcript can render the prompt as that
// call's own row rather than in a modal outside the conversation.
type AskUserFunc func(ctx context.Context, sessionID, callID string, questions []question.Question) (question.Reply, error)

// maxAskUserQuestions caps a batch so the dialog stays a short set of screens
// rather than an interrogation. The guidance in the system prompt asks for 2-5.
const maxAskUserQuestions = 5

// AskUserTool puts a small batch of questions to the user and waits for the
// answers. It is the channel for whatever only the user can tell the agent — a
// preference, a constraint, a choice with real trade-offs, or a step of
// something they are meant to play along with (a quiz, a survey, a
// walk-through). What the agent can find out for itself — from the code, a
// file, the web, a command — does not belong here. The batch is rendered as
// paginated screens in one dialog; the answers come back as the tool result and
// the turn continues. It is a blocking round trip — the turn pauses until the
// user answers (or the run is cancelled).
//
// A screen can depend on an earlier answer: give a question an id and gate the
// next one on it with showWhen, so the user only ever sees the branch that
// applies to them. The result reports both the answers given and which screens
// were skipped, so the model can see the path the user took.
//
// It is only offered to an interactive session: the tool is registered where a
// question manager exists and the loop only offers it under permission gating
// (see LoopRunner.RunLoop). Headless runs and sub-agents never see it.
type AskUserTool struct {
	Ask AskUserFunc
}

func (AskUserTool) ID() string { return "ask_user" }

func (AskUserTool) Description() string {
	return "Put a small batch of questions to the user and wait for their answers. " +
		"Whatever you would otherwise ask in prose, ask here instead — including a back-and-forth the user is meant to play along with " +
		"(a quiz, a survey, a walk-through): each question becomes a screen with buttons, so one click answers it. " +
		"Reserve it for what only a person can tell you — a preference, a constraint, a choice between approaches with real trade-offs. " +
		"Anything you can find out yourself (in the source code, in a file, on the web, by running a command) you look up instead; " +
		"do not ask it here, and do not use it to confirm an obvious next step. " +
		"Ask everything you need in ONE call (1-5 questions; one is allowed): each question has a short header, the question text, and — for a choice — 2-6 concrete options you propose " +
		"(options are not required, and the user can always type their own answer instead), marked multi-select only when several options may apply at once. " +
		"When one screen should depend on an earlier answer, give the earlier question an id (ids must be unique across the batch) and set showWhen on the later one — copy the option labels exactly, as showWhen.options labels are unvalidated and a typo silently dead-ends that branch — " +
		"so the user only sees the branch that applies to them; the result tells you which screens were shown and which were skipped for not matching. " +
		"The turn pauses until the user answers."
}

func (AskUserTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"questions": {
				"type": "array",
				"description": "The batch of questions, shown one per screen. Ask everything you need in one call (1-5 questions).", 
				"minItems": 1,
				"maxItems": 5,
				"items": {
					"type": "object",
					"properties": {
						"id": {
							"type": "string",
							"description": "A short slug (e.g. \"store\") so a later question can branch on this one's answer via showWhen. Optional."
						},
						"header": {
							"type": "string",
							"description": "A short (2-5 word) title for the question, shown as the screen's heading, e.g. \"Storage choice\"."
						},
						"question": {
							"type": "string",
							"description": "The question itself, in one clear sentence."
						},
						"multiSelect": {
							"type": "boolean",
							"description": "Allow several options to be selected at once. Default false (pick one). Use it only when options are not mutually exclusive."
						},
						"showWhen": {
							"type": "object",
							"description": "Show this screen only when an earlier question's answer matches. Omit to always show it. Branching is evaluated as the user answers, so the user only sees the branch that applies.",
							"properties": {
								"question": {
									"type": "string",
									"description": "The id of an earlier question in this batch."
								},
								"options": {
									"type": "array",
									"items": {"type": "string"},
									"description": "Option labels of that question — copy them exactly: they are unvalidated, and a typo silently dead-ends this branch. The screen shows when any was selected. Omit to match any answer at all."
								},
								"not": {
									"type": "boolean",
									"description": "Invert the match: show when none of the options was selected."
								}
							},
							"required": ["question"]
						},
						"options": {
							"type": "array",
							"description": "Optional. For a choice: 2-6 concrete answers you propose, in preference order. Options are not required, and the user can always type an answer of their own, so this need not be exhaustive.",
							"minItems": 2,
							"maxItems": 6,
							"items": {
								"type": "object",
								"properties": {
									"label": {
										"type": "string",
										"description": "The option's short label, e.g. \"Postgres\"."
									},
									"description": {
										"type": "string",
										"description": "One line explaining the option or its trade-off."
									}
								},
								"required": ["label"]
							}
						}
					},
					"required": ["question"]
				}
			}
		},
		"required": ["questions"]
	}`)
}

func (t AskUserTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var input struct {
		Questions []question.Question `json:"questions"`
	}
	if err := DecodeArgs(args, &input); err != nil {
		return Result{}, fmt.Errorf("parse args: %w", err)
	}
	if len(input.Questions) == 0 {
		return Result{Output: "questions is required — put the batch you need answered in the questions array"}, nil
	}
	if len(input.Questions) > maxAskUserQuestions {
		return Result{Output: fmt.Sprintf("too many questions (%d) — ask at most %d in one call", len(input.Questions), maxAskUserQuestions)}, nil
	}
	if msg := validateBranching(input.Questions); msg != "" {
		return Result{Output: msg}, nil
	}
	if t.Ask == nil {
		return Result{Output: "ask_user is not available in this environment — proceed on your own judgement and say what you assumed"}, nil
	}

	title := "questions"
	if h := input.Questions[0].Header; h != "" {
		title = h
	}

	reply, err := t.Ask(ctx, string(tctx.SessionID), tctx.CallID, input.Questions)
	if err != nil {
		// Mirrors the permission deny path: the wait ended because the run was
		// cancelled, so the error unwinds the loop rather than being reported
		// to the model as a tool result it should react to.
		return Result{}, err
	}
	return Result{Title: title, Output: formatAnswers(input.Questions, reply), Metadata: askUserMetadata(input.Questions, reply)}, nil
}

// askUserMetadata hands the resolved batch to the transcript, so an answered
// question reads in history as a card — the questions as they were put, the
// answers as they were given, and which screens the branching actually showed
// — rather than as the tool result text the user would have to parse. Keys are
// flat and camelCase like the other tools' metadata (analyzeImage*,
// deepSearch*, syntax*).
func askUserMetadata(questions []question.Question, reply question.Reply) map[string]any {
	answers := make([]question.Answer, len(questions))
	copy(answers, reply.Answers)
	return map[string]any{
		"askUserQuestions": questions,
		"askUserAnswers":   answers,
		"askUserVisible":   question.Visibility(questions, question.AnswersByID(questions, reply)),
	}
}

// validateBranching checks the showWhen graph before the batch goes on screen,
// so a branch that can never resolve — a forward reference, a missing id, an
// unknown option — is reported to the model as a call to fix rather than
// silently rendering no screen at all.
func validateBranching(qs []question.Question) string {
	seen := map[string]bool{}
	for i, q := range qs {
		// Answers are keyed by id, so a duplicate id maps two screens onto
		// one answer: whichever came later silently overwrites the earlier
		// one. Checked first, and regardless of showWhen conditionality —
		// a skipped screen still carries an id, and the map does not know
		// which screens were actually shown.
		if q.ID != "" && seen[q.ID] {
			return fmt.Sprintf("question %d repeats the id %q — ids must be unique across the batch, since answers are keyed by id and a duplicate would overwrite the earlier answer", i+1, q.ID)
		}
		if q.ShowWhen == nil {
			if q.ID != "" {
				seen[q.ID] = true
			}
			continue
		}
		c := q.ShowWhen
		if c.Question == "" {
			return fmt.Sprintf("question %d has showWhen but names no question to branch on", i+1)
		}
		if c.Question == q.ID && q.ID != "" {
			return fmt.Sprintf("question %d's showWhen refers to itself", i+1)
		}
		if !seen[c.Question] {
			return fmt.Sprintf("question %d's showWhen refers to %q, which is not an earlier question with that id", i+1, c.Question)
		}
		if q.ID != "" {
			seen[q.ID] = true
		}
	}
	return ""
}

// formatAnswers renders the answered batch back to the model, reporting the path
// the user took: every screen that was shown and what was given for it, then the
// screens skipped because their branch did not apply. The model sees both, so a
// branch it declared but the user never reached is not mistaken for a blank
// answer, and it knows which decision path the user actually followed.
func formatAnswers(questions []question.Question, reply question.Reply) string {
	answers := question.AnswersByID(questions, reply)
	visible := question.Visibility(questions, answers)

	var b strings.Builder
	b.WriteString("The user answered:\n")
	for i, q := range questions {
		if !visible[i] {
			continue
		}
		label := q.Header
		if label == "" {
			label = q.Question
		}
		fmt.Fprintf(&b, "\n%d. %s\n", i+1, label)
		if q.Header != "" {
			fmt.Fprintf(&b, "   Q: %s\n", q.Question)
		}

		var a question.Answer
		if i < len(reply.Answers) {
			a = reply.Answers[i]
		}
		if len(a.Selected) > 0 {
			fmt.Fprintf(&b, "   Selected: %s\n", strings.Join(a.Selected, ", "))
		}
		if a.Text != "" {
			fmt.Fprintf(&b, "   Answer: %s\n", a.Text)
		}
		if len(a.Selected) == 0 && a.Text == "" {
			b.WriteString("   (no answer)\n")
		}
	}

	var skipped []string
	for i, q := range questions {
		if visible[i] {
			continue
		}
		name := q.Header
		if name == "" {
			name = q.Question
		}
		skipped = append(skipped, name)
	}
	if len(skipped) > 0 {
		b.WriteString("\nSkipped, because the earlier answers did not select their showWhen options: ")
		b.WriteString(strings.Join(skipped, "; "))
		b.WriteString("\n")
	}
	return b.String()
}
