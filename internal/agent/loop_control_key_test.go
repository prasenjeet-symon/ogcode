package agent

import "testing"

// TestPushNoticeKeyDedupeSameKeyDifferentText pins Key identity: a re-push
// carrying the same Key is the same report even when its Text gained a line
// (a child appending to its report), so only the first copy ever queues.
func TestPushNoticeKeyDedupeSameKeyDifferentText(t *testing.T) {
	lc := NewLoopControl()
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "dev-1 done\n\npart one", Cause: "teammate"})
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "dev-1 done\n\npart one\nappended line", Cause: "teammate"})
	if got := lc.PendingNoticeCount(); got != 1 {
		t.Fatalf("pending = %d, want 1 (same Key, grown Text, must dedupe)", got)
	}
	batch := lc.DrainNotices()
	if len(batch) != 1 || batch[0].Text != "dev-1 done\n\npart one" {
		t.Fatalf("drain = %+v, want the first copy only", batch)
	}
	if got := lc.DeliveredNotices(); len(got) != 1 {
		t.Fatalf("delivered = %+v, want exactly one", got)
	}
	// Push after drain with the same Key (and yet another Text) still dedupes
	// against the delivered accumulator: one report per turn, not one per push.
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "dev-1 done\n\nyet another line", Cause: "teammate"})
	if got := lc.PendingNoticeCount(); got != 0 {
		t.Fatalf("pending after re-push = %d, want 0 (delivered Key dedupes)", got)
	}
	if got := lc.DeliveredNotices(); len(got) != 1 {
		t.Fatalf("delivered after re-push = %+v, want still exactly one", got)
	}
}

// TestPushNoticeEmptyKeyFallsBackToTextDedupe pins back-compat: notices
// without a Key (existing callers, existing tests) still dedupe on exact
// Text, against both the queue and the delivered accumulator.
func TestPushNoticeEmptyKeyFallsBackToTextDedupe(t *testing.T) {
	lc := NewLoopControl()
	lc.PushNotice(Notice{Text: "same report", Cause: "teammate"})
	lc.PushNotice(Notice{Text: "same report", Cause: "teammate"})
	if got := lc.PendingNoticeCount(); got != 1 {
		t.Fatalf("pending = %d, want 1 (empty-Key exact-Text dedupe)", got)
	}
	lc.DrainNotices()
	lc.PushNotice(Notice{Text: "same report", Cause: "teammate"})
	lc.PushNotice(Notice{Text: "same report\nplus a line", Cause: "teammate"})
	if got := lc.PendingNoticeCount(); got != 1 {
		t.Fatalf("pending after drain = %d, want 1 (delivered Text dedupes, grown Text queues)", got)
	}
	if got := lc.DeliveredNotices(); len(got) != 1 {
		t.Fatalf("delivered = %+v, want exactly one", got)
	}
}

// TestPushNoticeDifferentKeysIdenticalTextBothQueue pins Key-wins over Text
// at push time: two reports with different Keys are distinct even when
// their rendered Text is byte-identical.
func TestPushNoticeDifferentKeysIdenticalTextBothQueue(t *testing.T) {
	lc := NewLoopControl()
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "identical", Cause: "teammate"})
	lc.PushNotice(Notice{Key: "teammate:dev-2", Text: "identical", Cause: "teammate"})
	if got := lc.PendingNoticeCount(); got != 2 {
		t.Fatalf("pending = %d, want 2 (different Keys, identical Text)", got)
	}
}

// TestDigestBudgetFreshOnceThenTwoDigestsThenDrops pins the headline budget:
// a notice reads full once as fresh, headlines twice as digest, and is
// excluded from later takes in the same turn. deliveredNotices itself is
// untouched (its appends stay as-is) — the exclusion is at take time.
func TestDigestBudgetFreshOnceThenTwoDigestsThenDrops(t *testing.T) {
	lc := NewLoopControl()
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "dev-1 done\n\ndetail", Cause: "teammate"})
	lc.DrainNotices()

	fresh, digest := lc.TakeNoticesForInjection()
	if len(fresh) != 1 || len(digest) != 0 {
		t.Fatalf("take 1 = fresh %+v digest %+v, want the report fresh once", fresh, digest)
	}
	for i := 1; i <= 2; i++ {
		fresh, digest = lc.TakeNoticesForInjection()
		if len(fresh) != 0 || len(digest) != 1 || digest[0].Key != "teammate:dev-1" {
			t.Fatalf("take %d = fresh %+v digest %+v, want digest #%d", i+1, fresh, digest, i)
		}
	}
	fresh, digest = lc.TakeNoticesForInjection()
	if len(fresh) != 0 || len(digest) != 0 {
		t.Fatalf("take 4 = fresh %+v digest %+v, want the report dropped (budget exhausted)", fresh, digest)
	}
	if got := lc.DeliveredNotices(); len(got) != 1 {
		t.Fatalf("deliveredNotices = %+v, want the one notice retained", got)
	}
}

// TestTakeExcludesDeliveredWhoseKeyIsFresh pins the Take fresh-vs-digest OR
// match on the Key arm: a delivered notice whose Key matches a fresh notice
// (same report, Text grown) is not re-headlined from its older copy, while
// its own repeated digests still count against the budget once it is no
// longer fresh.
func TestTakeExcludesDeliveredWhoseKeyIsFresh(t *testing.T) {
	lc := NewLoopControl()
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "dev-1 done v1", Cause: "teammate"})
	lc.DrainNotices()
	lc.TakeNoticesForInjection()

	// A fresh copy of the same report (same Key, grown Text) arrives in
	// unshown, the way a restore or a re-drain would stage it.
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "dev-1 done v1\nappended", Cause: "teammate"})
	if lc.PendingNoticeCount() != 0 {
		t.Fatalf("push of a delivered Key queued = %d, want 0", lc.PendingNoticeCount())
	}
	// Stage the fresh copy directly: a restored take carries Text the push
	// dedup would have dropped, which is exactly the case the OR match
	// exists for.
	lc.RestoreNotices([]Notice{{Key: "teammate:dev-1", Text: "dev-1 done v1\nappended", Cause: "teammate"}})
	fresh, digest := lc.TakeNoticesForInjection()
	if len(fresh) != 1 {
		t.Fatalf("take = fresh %+v, want the same-Key copy fresh", fresh)
	}
	if len(digest) != 0 {
		t.Fatalf("take = digest %+v, want the delivered copy excluded by Key match", digest)
	}
}

// TestRestoreSkipsSameKeyUnshown pins the Restore unshown check on the Key
// arm: restoring a copy whose Text grew but whose Key matches an unshown
// notice is skipped, so a gap restart cannot double-queue the report.
func TestRestoreSkipsSameKeyUnshown(t *testing.T) {
	lc := NewLoopControl()
	lc.PushNotice(Notice{Key: "teammate:dev-1", Text: "dev-1 done v1", Cause: "teammate"})
	lc.DrainNotices()
	take, _ := lc.TakeNoticesForInjection()
	_ = take
	// Restart hands back a grown-Text copy of the same report.
	lc.RestoreNotices([]Notice{{Key: "teammate:dev-1", Text: "dev-1 done v1\nappended", Cause: "teammate"}})
	lc.RestoreNotices([]Notice{{Key: "teammate:dev-1", Text: "dev-1 done v1\nappended again", Cause: "teammate"}})
	fresh, digest := lc.TakeNoticesForInjection()
	if len(fresh) != 1 || fresh[0].Text != "dev-1 done v1\nappended" {
		t.Fatalf("take = fresh %+v, want exactly one unshown copy (the first restore)", fresh)
	}
	if len(digest) != 0 {
		t.Fatalf("take = digest %+v, want none while the report is fresh", digest)
	}
}

// TestTakeDigestExcludesByTextForUnkeyedNotices pins the Text arm of the OR
// match for notices that carry no Key: an unkeyed delivered notice whose
// Text matches a fresh one is still excluded from that take's digest (the
// contract loop_board_dispatch_test.go pins from the outside).
func TestTakeDigestExcludesByTextForUnkeyedNotices(t *testing.T) {
	lc := NewLoopControl()
	lc.PushNotice(Notice{Text: "unkeyed report", Cause: "reminder"})
	lc.DrainNotices()
	fresh, digest := lc.TakeNoticesForInjection()
	if len(fresh) != 1 || len(digest) != 0 {
		t.Fatalf("take 1 = fresh %+v digest %+v, want the report fresh once", fresh, digest)
	}
	// Second take inventories the delivered notice as a digest...
	fresh, digest = lc.TakeNoticesForInjection()
	if len(fresh) != 0 || len(digest) != 1 {
		t.Fatalf("take 2 = fresh %+v digest %+v, want one digest", fresh, digest)
	}
	// ...and a fresh copy with the same Text (restored, unkeyed) excludes
	// the delivered copy from the digest via the Text match.
	lc.RestoreNotices([]Notice{{Text: "unkeyed report", Cause: "reminder"}})
	fresh, digest = lc.TakeNoticesForInjection()
	if len(fresh) != 1 || len(digest) != 0 {
		t.Fatalf("take 3 = fresh %+v digest %+v, want fresh only (Text match excludes digest)", fresh, digest)
	}
}
