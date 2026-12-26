package tool

import (
	"bytes"
	"context"
	"os"

	"github.com/prasenjeet-symon/ogcode/internal/filechange"
)

// shellSnapshot is one tracked file's bytes as they were before a shell
// command ran: the fingerprint the gate last saw, plus the content itself
// when it fits the baseline cap and is text. observeShell compares the
// post-command fingerprint against it and, on change, hands the bytes to
// Record as the session baseline (attributed to the running session via
// BaselineSession — the change row itself stays unattributed).
type shellSnapshot struct {
	fp      filechange.Fingerprint
	content []byte
	known   bool // content captured (existed and readable, within cap, text)
	existed bool
	hasFP   bool
}

// snapshotShellFiles reads every tracked file's current bytes BEFORE the
// command runs, under the same per-file lock write/edit take, so a tool
// mutation cannot land mid-snapshot. Files over the baseline cap, binary
// files, and unreadable files snapshot with known=false: they can still be
// fingerprint-compared and recorded, they just contribute no baseline.
func snapshotShellFiles(tctx Context) map[string]shellSnapshot {
	out := map[string]shellSnapshot{}
	log := tctx.fileLog()
	if log == nil {
		return out
	}
	for _, key := range log.Files() {
		unlock := lockFileKey(key)
		snap := shellSnapshot{fp: filechange.FingerprintOf(key), hasFP: true}
		if _, ok := log.Fingerprint(key); !ok {
			snap.hasFP = false
		}
		if snap.hasFP && snap.fp.Exists {
			if data, err := os.ReadFile(key); err == nil &&
				len(data) <= filechange.BaselineMaxBytes && !bytes.Contains(data, []byte{0}) {
				snap.content, snap.known, snap.existed = data, true, true
			}
		} else if snap.hasFP {
			// The gate's last fingerprint says the file existed, but it is
			// gone now (deleted outside a tool). The pre-command state is
			// "absent" as far as any bytes we can capture — known only if
			// we are sure: a fingerprint of not-exists from the gate means
			// absent, anything else is unreadable, not absent.
			if gf, ok := log.Fingerprint(key); ok && !gf.Exists {
				snap.known = true
			}
		}
		out[key] = snap
		unlock()
	}
	return out
}

// observeShell records what a shell command changed among the files the gate
// knows, so a mutation made through bash is visible to the read-bookmark gate:
// the command itself cannot be gated — it is a shell, not a file write — but
// the files it leaves behind can be.
//
// Only files the gate has already seen are compared: the ones a session read or
// a tool wrote in this project. That is exactly the set a refusal can be owed
// on — a file nobody read carries no bookmark, so changing it can stale
// nothing — and it keeps a build's artifacts out of the history.
//
// The comparison is the fingerprint stored at the last read or write: size and
// modification time, not content. It can miss a rewrite that keeps both (same
// length, inside one filesystem timestamp tick), which is why the change it
// records carries no diff and the refusal tells the caller to re-read.
//
// The change is recorded unattributed, and no bookmark moves. A shell command
// is not a read: the gate never held the bytes, so it cannot say who wrote
// them — the file may have been rewritten by this command, by another session,
// or by a process the gate cannot see, and a size and an mtime do not tell the
// three apart. Crediting the session that happened to run the command would
// excuse exactly the foreign change it has to be refused by, and would name the
// wrong author to everyone else. So the observer is refused like any other
// session until it re-reads the file, which is what a stale refusal asks for.
//
// The one attribution exception is the session baseline (Changes panel): the
// pre-command snapshot taken for this command is handed to Record with
// BaselineSession set to the running session, so the session that ran the
// command gets the file in its panel. The row and the gate stay unattributed.
func observeShell(ctx context.Context, tctx Context, command string, pre map[string]shellSnapshot) {
	log := tctx.fileLog()
	if log == nil {
		return
	}
	for _, key := range log.Files() {
		// The whole compare-and-record runs under the same lock write and edit
		// take, and the before-fingerprint is snapshotted inside it: a change
		// the gate can see — a tool write, or the command before this one —
		// then cannot land between the snapshot and the record and leave this
		// command a duplicate row for bytes it did not change. Record stamps
		// the file's new fingerprint, which is the state the next command's
		// snapshot is measured against — a deleted file included, so a later
		// re-creation is caught too — and with no Session it leaves every
		// bookmark alone.
		unlock := lockFileKey(key)
		before, ok := log.Fingerprint(key)
		if !ok {
			unlock()
			continue
		}
		if after := filechange.FingerprintOf(key); after != before {
			ch := filechange.Change{
				Agent: tctx.Agent,
				Tool:  "bash",
				// The command is the description: it is what the author was
				// doing, and it is all a refused session is told about how.
				Note: command,
				// There is no diff to show — the gate never held the bytes —
				// and saying so is better than an empty change.
				DiffOmitted: true,
			}
			// Baseline from the pre-command snapshot, only when the snapshot
			// fingerprint still matches the gate's last-seen state — if a
			// tool write landed between snapshot and command, the gate's
			// fingerprint moved and the snapshot is stale for this command.
			if snap, seen := pre[key]; seen && snap.hasFP && snap.fp == before && snap.known {
				ch.BaselineSession = tctx.SessionID
				ch.BeforeKnown = true
				if snap.existed {
					ch.Before = snap.content
				}
			}
			log.Record(ctx, key, ch)
		}
		unlock()
	}
}
