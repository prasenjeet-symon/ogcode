package session

import "testing"

// Delete takes the rows other tables key by the session's id — the ones no
// foreign key cascades to — and leaves every other session's rows alone.
func TestDeleteTakesSessionKeyedRows(t *testing.T) {
	store, gone := utilityTestStore(t)
	kept := NewSessionID()
	if err := store.Create(&Session{
		ID: kept, Directory: "/p", Title: "kept",
		SessionType: "build", CreatedAt: Now(), UpdatedAt: Now(),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	seed := func(stmt string, args ...any) {
		t.Helper()
		if _, err := store.db.Exec(stmt, args...); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	for _, id := range []SessionID{gone, kept} {
		sid := string(id)
		seed(`INSERT INTO board_agent (id, directory, handle, session_id, created_at, updated_at) VALUES (?, '/p', ?, ?, 0, 0)`, "b-"+sid, "h-"+sid, sid)
		seed(`INSERT INTO agent_timer (id, session_id, note, fire_at, status, created_at, updated_at) VALUES (?, ?, 'n', 0, 'pending', 0, 0)`, "t-"+sid, sid)
		seed(`INSERT INTO memory_search (ref, kind, session_id, project_id, indexed_at) VALUES (?, 'turn', ?, 'proj', 0)`, "r-"+sid, sid)
		seed(`INSERT INTO memory_search_fts (rowid, title, labels, body)
		      SELECT rowid, 'title', '[]', 'body' FROM memory_search WHERE ref = ?`, "r-"+sid)
		seed(`INSERT INTO memory_turn_index (path, session_id, indexed_at) VALUES (?, ?, 0)`, "/m/"+sid, sid)
		seed(`INSERT INTO file_bookmark (directory, path, session_id, rev, updated_at) VALUES ('/p', 'f.go', ?, 1, 0)`, sid)
		seed(`INSERT INTO session_ui_prefs (session_id, browser_panel_collapsed, browser_panel_mode, browser_panel_url, time_updated) VALUES (?, 0, 'web', 'https://example.com/', 0)`, sid)
		if err := store.CreateMessage(&MessageInfo{ID: NewMessageID(), SessionID: id, Role: RoleUser, CreatedAt: Now()}); err != nil {
			t.Fatalf("create message: %v", err)
		}
	}
	// A roster row with no session at all must survive any session's delete.
	seed(`INSERT INTO board_agent (id, directory, handle, created_at, updated_at) VALUES ('b-none', '/p', 'h-none', 0, 0)`)

	if err := store.Delete(gone); err != nil {
		t.Fatalf("delete: %v", err)
	}

	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := store.db.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatalf("count %q: %v", query, err)
		}
		return n
	}
	tables := []string{"board_agent", "agent_timer", "memory_search", "memory_turn_index", "file_bookmark", "message", "session_ui_prefs"}
	for _, table := range tables {
		if n := count(`SELECT COUNT(*) FROM `+table+` WHERE session_id = ?`, string(gone)); n != 0 {
			t.Errorf("%s keeps %d rows of the deleted session", table, n)
		}
		if n := count(`SELECT COUNT(*) FROM `+table+` WHERE session_id = ?`, string(kept)); n != 1 {
			t.Errorf("%s holds %d rows of the other session, want 1", table, n)
		}
	}
	if n := count(`SELECT COUNT(*) FROM memory_search_fts`); n != 1 {
		t.Errorf("the search mirror holds %d rows, want only the other session's", n)
	}
	if n := count(`SELECT COUNT(*) FROM board_agent WHERE id = 'b-none'`); n != 1 {
		t.Error("the roster row with no session was deleted")
	}
	if got, err := store.Get(gone); err != nil || got != nil {
		t.Errorf("the session row survives its delete: %+v, %v", got, err)
	}

	// Deleting a session that is already gone is not an error.
	if err := store.Delete(gone); err != nil {
		t.Errorf("second delete: %v", err)
	}
}
