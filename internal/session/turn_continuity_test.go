package session

import "testing"

// The footer's continuity status is stamped by two independent writers that
// land at different times. MarkTurnContinuity must merge each half into the
// stored JSON without the later stamp resurrecting the earlier half's zero
// or disturbing fields the loop wrote in between (finish, skills).
func TestMarkTurnContinuityMergesHalves(t *testing.T) {
	store, sessID := turnSummaryTestStore(t)

	msg := &MessageInfo{
		ID:        NewMessageID(),
		SessionID: sessID,
		Role:      RoleAssistant,
		Finish:    strPtr("stop"),
		Skills:    []string{"demo-knowledge"},
		CreatedAt: Now(),
	}
	if err := store.CreateMessage(msg); err != nil {
		t.Fatalf("create message: %v", err)
	}

	// Summary lands first.
	info, err := store.MarkTurnContinuity(msg.ID, true, 1111)
	if err != nil {
		t.Fatalf("mark summary: %v", err)
	}
	if info == nil || info.Continuity == nil {
		t.Fatalf("after summary stamp: got %+v, want continuity set", info)
	}
	if info.Continuity.SummarizedAt != 1111 || info.Continuity.MemoryAt != 0 {
		t.Errorf("after summary stamp: %+v, want {1111 0}", info.Continuity)
	}
	if info.ContinuityLanded.SummarizedAt != 1111 {
		t.Errorf("ContinuityLanded = %+v, want summarizedAt carried for re-publication", info.ContinuityLanded)
	}
	if len(info.Skills) != 1 || info.Skills[0] != "demo-knowledge" {
		t.Errorf("skills clobbered by stamp: %v", info.Skills)
	}
	if info.Finish == nil || *info.Finish != "stop" {
		t.Errorf("finish clobbered by stamp: %v", info.Finish)
	}

	// Memory lands second: the summary half must survive.
	info, err = store.MarkTurnContinuity(msg.ID, false, 2222)
	if err != nil {
		t.Fatalf("mark memory: %v", err)
	}
	if info.Continuity.SummarizedAt != 1111 || info.Continuity.MemoryAt != 2222 {
		t.Errorf("after memory stamp: %+v, want {1111 2222}", info.Continuity)
	}
	if info.ContinuityLanded.MemoryAt != 2222 || info.ContinuityLanded.SummarizedAt != 1111 {
		t.Errorf("ContinuityLanded = %+v, want both halves", info.ContinuityLanded)
	}

	// The re-read through the normal path carries both halves — and the
	// write-side-only ContinuityLanded does not come back from storage.
	got, err := store.GetMessage(msg.ID)
	if err != nil {
		t.Fatalf("get message: %v", err)
	}
	if got == nil || got.Info.Continuity == nil {
		t.Fatalf("stored message: %+v, want continuity set", got)
	}
	if got.Info.Continuity.SummarizedAt != 1111 || got.Info.Continuity.MemoryAt != 2222 {
		t.Errorf("stored continuity = %+v, want {1111 2222}", got.Info.Continuity)
	}
	if got.Info.ContinuityLanded != (TurnContinuity{}) {
		t.Errorf("ContinuityLanded persisted = %+v, want zero", got.Info.ContinuityLanded)
	}
}

func TestMarkTurnContinuityMissingMessageAndNilStore(t *testing.T) {
	store, _ := turnSummaryTestStore(t)

	info, err := store.MarkTurnContinuity(NewMessageID(), true, 1)
	if err != nil || info != nil {
		t.Errorf("missing message = (%v, %v), want (nil, nil)", info, err)
	}

	var nilStore *Store
	info, err = nilStore.MarkTurnContinuity(NewMessageID(), false, 1)
	if err != nil || info != nil {
		t.Errorf("nil store = (%v, %v), want (nil, nil)", info, err)
	}
}

func strPtr(s string) *string { return &s }
