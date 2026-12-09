package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/project"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// nextEvent drains a bus subscription until one event of the wanted type
// arrives, so a test does not depend on what else the turn-end path published.
func nextEvent(t *testing.T, ch <-chan bus.Event, eventType string) bus.Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case evt := <-ch:
			if evt.Type == eventType {
				return evt
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", eventType)
			return bus.Event{}
		}
	}
}

func sessionIdOf(t *testing.T, evt bus.Event) string {
	t.Helper()
	var props map[string]any // the payload now mixes the id with landed flags
	if err := json.Unmarshal(evt.Properties, &props); err != nil {
		t.Fatalf("decode event properties: %v", err)
	}
	id, _ := props["sessionId"].(string)
	return id
}

// rememberedFlags decodes which continuity records the turn.remembered
// payload reports as landed — the footer's memory/summary status.
func rememberedFlags(t *testing.T, evt bus.Event) (summaryLanded, memoryLanded bool) {
	t.Helper()
	var props map[string]any
	if err := json.Unmarshal(evt.Properties, &props); err != nil {
		t.Fatalf("decode event properties: %v", err)
	}
	summaryLanded, _ = props["summaryLanded"].(bool)
	memoryLanded, _ = props["memoryLanded"].(bool)
	return summaryLanded, memoryLanded
}

// lastAssistantContinuity reloads the session's messages and reports the
// stamps on its newest assistant message.
func lastAssistantContinuity(t *testing.T, lr *LoopRunner, sessID session.SessionID) *session.TurnContinuity {
	t.Helper()
	msgs, err := lr.Store.GetMessages(sessID, "", 1000)
	if err != nil {
		t.Fatalf("load messages: %v", err)
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Info.Role == session.RoleAssistant {
			return msgs[i].Info.Continuity
		}
	}
	return nil
}

// assertNoSecondRemembered fails when a second turn.remembered arrives for the
// same turn, which would run the composer's bloom twice.
func assertNoSecondRemembered(t *testing.T, ch <-chan bus.Event) {
	t.Helper()
	settle := time.After(200 * time.Millisecond)
	for {
		select {
		case extra := <-ch:
			if extra.Type == "turn.remembered" {
				t.Fatal("turn.remembered published twice for one turn")
			}
		case <-settle:
			return
		}
	}
}

// The composer's "turn remembered" bloom keys off this event. With the memory
// corpus off the summary is the turn's only continuity write, so the rememberer
// must still announce the turn — otherwise an OGCODE_TURN_MEMORY=0 install
// would never light the composer.
// Its payload names the summary as the landed record (and memory as not),
// and the stamp the writer left on the turn's last assistant message is what
// the footer reads after a reload.
func TestWriteTurnSummary_PublishesTurnRememberedWithoutMemory(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	lr.TurnSummary = true // memory stays off: TurnMemory false, MemFiles is set
	events := lr.Bus.SubscribeAll()
	p := &recordingProvider{text: `{"summary":"Did the work.","briefing":""}`}
	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
	rem := newTurnRememberer(lr, sess.ID)
	rem.targetID = lastAssistantMessageID(msgs)

	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	rem.announce()
	waitTurnSummary(context.Background(), sess.ID)

	evt := nextEvent(t, events, "turn.remembered")
	if got := sessionIdOf(t, evt); got != string(sess.ID) {
		t.Errorf("sessionId = %q, want %q", got, sess.ID)
	}
	if summaryLanded, memoryLanded := rememberedFlags(t, evt); !summaryLanded || memoryLanded {
		t.Errorf("flags = (summary %v, memory %v), want (true, false)", summaryLanded, memoryLanded)
	}
	if c := lastAssistantContinuity(t, lr, sess.ID); c == nil || c.SummarizedAt == 0 || c.MemoryAt != 0 {
		t.Errorf("continuity = %+v, want summarizedAt stamped, memoryAt unset", c)
	}
	assertNoSecondRemembered(t, events)
}

// With both writers armed the rememberer waits for the memory writer, which
// serializes behind the summary: one event per turn, after both records exist.
func TestWriteTurnMemory_PublishesTurnRememberedOnce(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	lr.TurnMemory = true
	lr.TurnSummary = true
	events := lr.Bus.SubscribeAll()
	p := &recordingProvider{text: "# Turn memory\n\nDid the work."}
	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
	rem := newTurnRememberer(lr, sess.ID)
	rem.targetID = lastAssistantMessageID(msgs)

	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	lr.writeTurnMemory(context.Background(), sess.ID, sess, p, "mock-model", msgs, idx, text, digest, rem)
	rem.announce()
	lr.MemBarrier.Wait(context.Background(), project.Resolve(lr.Dir))

	evt := nextEvent(t, events, "turn.remembered")
	if got := sessionIdOf(t, evt); got != string(sess.ID) {
		t.Errorf("sessionId = %q, want %q", got, sess.ID)
	}
	if summaryLanded, memoryLanded := rememberedFlags(t, evt); !summaryLanded || !memoryLanded {
		t.Errorf("flags = (summary %v, memory %v), want (true, true)", summaryLanded, memoryLanded)
	}
	if c := lastAssistantContinuity(t, lr, sess.ID); c == nil || c.SummarizedAt == 0 || c.MemoryAt == 0 {
		t.Errorf("continuity = %+v, want both halves stamped", c)
	}
	assertNoSecondRemembered(t, events)
}

// An armed memory writer that bails before it can write anything (no background
// provider, or a failed file write) must not swallow the announcement: the
// summary already landed, so the turn is remembered all the same. The old "the
// last writer announces" rule dropped exactly this event.
func TestTurnRemembered_SurvivesAMemoryWriterThatBails(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	lr.TurnSummary = true
	lr.TurnMemory = true
	events := lr.Bus.SubscribeAll()
	p := &recordingProvider{text: `{"summary":"Did the work.","briefing":""}`}
	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
	rem := newTurnRememberer(lr, sess.ID)
	rem.targetID = lastAssistantMessageID(msgs)

	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	// A nil provider is writeTurnMemory's synchronous bail, before it can write
	// any record of its own.
	lr.writeTurnMemory(context.Background(), sess.ID, nil, nil, "mock-model", msgs, idx, text, digest, rem)
	rem.announce()

	waitTurnSummary(context.Background(), sess.ID)
	evt := nextEvent(t, events, "turn.remembered")
	if got := sessionIdOf(t, evt); got != string(sess.ID) {
		t.Errorf("sessionId = %q, want %q", got, sess.ID)
	}
	if summaryLanded, memoryLanded := rememberedFlags(t, evt); !summaryLanded || memoryLanded {
		t.Errorf("flags = (summary %v, memory %v), want (true, false): the bailed writer must not claim a landing", summaryLanded, memoryLanded)
	}
	if c := lastAssistantContinuity(t, lr, sess.ID); c == nil || c.SummarizedAt == 0 || c.MemoryAt != 0 {
		t.Errorf("continuity = %+v, want summarizedAt stamped, memoryAt unset", c)
	}
	assertNoSecondRemembered(t, events)
}

// Nothing on disk means nothing to announce: writers that all bail must leave
// the composer alone.
func TestTurnRememberer_SilentWhenNoWriterLanded(t *testing.T) {
	lr, sess := scribeRunner(t)
	events := lr.Bus.SubscribeAll()
	rem := newTurnRememberer(lr, sess.ID)

	end := rem.writer(true)
	end(false)
	rem.announce()

	settle := time.After(100 * time.Millisecond)
	for {
		select {
		case evt := <-events:
			if evt.Type == "turn.remembered" {
				t.Fatal("turn.remembered published although no record landed")
			}
		case <-settle:
			return
		}
	}
}
