package db

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// migrateLockTimeout is how long Open waits for another process to finish
	// migrating the same database. Migrations normally take milliseconds; the
	// slow ones (an index or ANALYZE over a multi-GB project database) take
	// seconds. Past this the other process is stuck, and it is holding
	// SQLite's write lock too, so going ahead could only fail differently.
	migrateLockTimeout = 2 * time.Minute

	migrateLockPollMin = 10 * time.Millisecond
	migrateLockPollMax = 250 * time.Millisecond
)

// lockMigrations takes the exclusive migration lock for the database at path
// and returns the function that releases it.
//
// goose reads the list of applied versions first and opens each pending
// migration's transaction afterwards, never looking again. Two processes that
// open one database while a migration is pending — the shared
// ~/.ogcode/config.db, opened by every server, worker and CLI run — both see
// it as pending and both apply it. The second fails on "duplicate column
// name" at best and applies a data migration twice at worst. SQLite's own
// write lock cannot prevent that: the stale list is read before the lock is
// taken. Holding this lock across list-and-apply makes the second process
// list only after the first has finished.
//
// It is an OS advisory lock on <path>.migrate.lock. The kernel drops it when
// the holder exits, so a crash mid-migration never blocks the next start, and
// the file is left in place: removing it would race a process that has
// already opened the same inode.
//
// A lock that cannot be taken at all (a filesystem without advisory locks)
// only warns: migrating unserialized is what every earlier version did, and
// refusing to start would be the worse failure. A lock that stays held past
// migrateLockTimeout is an error.
func lockMigrations(path string) (unlock func(), err error) {
	noop := func() {}
	lockPath := migrateLockPath(path)
	if lockPath == "" {
		return noop, nil
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		slog.Warn("migration lock unavailable, migrating without it", "path", lockPath, "err", err)
		return noop, nil
	}

	deadline := time.Now().Add(migrateLockTimeout)
	delay := migrateLockPollMin
	announced := false
	for {
		held, err := tryLockFile(f)
		if err != nil {
			_ = f.Close()
			slog.Warn("migration lock unavailable, migrating without it", "path", lockPath, "err", err)
			return noop, nil
		}
		if !held {
			break
		}
		if !announced {
			slog.Info("waiting for another process to finish migrating", "path", path)
			announced = true
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("another ogcode process has held the migration lock %s for over %s", lockPath, migrateLockTimeout)
		}
		time.Sleep(delay)
		if delay *= 2; delay > migrateLockPollMax {
			delay = migrateLockPollMax
		}
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}

// migrateLockPath names the lock file that sits beside the database file, or
// "" for a database that has no file of its own to sit beside (an in-memory
// one). A file: URI is reduced to the path it names.
func migrateLockPath(path string) string {
	if strings.HasPrefix(path, "file:") {
		u, err := url.Parse(path)
		if err != nil {
			return ""
		}
		if u.Query().Get("mode") == "memory" {
			return ""
		}
		path = u.Path
		if path == "" {
			path = u.Opaque
		}
	}
	if path == "" || strings.HasPrefix(path, ":memory:") {
		return ""
	}
	return path + ".migrate.lock"
}
