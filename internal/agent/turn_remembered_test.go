package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/project"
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
	var props map[string]string
	if err := json.Unmarshal(evt.Properties, &props); err != nil {
		t.Fatalf("decode event properties: %v", err)
	}
	return props["sessionId"]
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
func TestWriteTurnSummary_PublishesTurnRememberedWithoutMemory(t *testing.T) {
	defer collapseSynthBackoff(t)()
	lr, sess := scribeRunner(t)
	lr.TurnSummary = true // memory stays off: TurnMemory false, MemFiles is set
	events := lr.Bus.SubscribeAll()
	p := &recordingProvider{text: `{"summary":"Did the work.","briefing":""}`}
	msgs, idx, text, digest := turnWriteArgs(t, lr.Store, sess.ID, "")
	rem := newTurnRememberer(lr, sess.ID)

	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	rem.announce()
	waitTurnSummary(context.Background(), sess.ID)

	evt := nextEvent(t, events, "turn.remembered")
	if got := sessionIdOf(t, evt); got != string(sess.ID) {
		t.Errorf("sessionId = %q, want %q", got, sess.ID)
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

	lr.writeTurnSummary(context.Background(), sess.ID, p, "mock-model", msgs, idx, text, digest, rem)
	lr.writeTurnMemory(context.Background(), sess.ID, sess, p, "mock-model", msgs, idx, text, digest, rem)
	rem.announce()
	lr.MemBarrier.Wait(context.Background(), project.Resolve(lr.Dir))

	evt := nextEvent(t, events, "turn.remembered")
	if got := sessionIdOf(t, evt); got != string(sess.ID) {
		t.Errorf("sessionId = %q, want %q", got, sess.ID)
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
	assertNoSecondRemembered(t, events)
}

// Nothing on disk means nothing to announce: writers that all bail must leave
// the composer alone.
func TestTurnRememberer_SilentWhenNoWriterLanded(t *testing.T) {
	lr, sess := scribeRunner(t)
	events := lr.Bus.SubscribeAll()
	rem := newTurnRememberer(lr, sess.ID)

	end := rem.writer()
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
