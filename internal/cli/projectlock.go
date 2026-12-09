package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// projectLock is an exclusive advisory lock on a project directory's
// .ogcode/server.lock — the same file, and the same flock, the server takes in
// internal/server. It keeps a one-shot `ogcode run` or `ogcode index` from
// opening the same SQLite database while a server (or another one-shot
// command) already holds the project: two writers would race each other's
// sessions.
//
// The file records only the owning pid, so a refused start can name the
// process that holds the project. The contents are informational only — the OS
// lock is the authority — so a file left behind by a crash never blocks a
// later start, and a server's lockfile (which also records its port) is read
// the same way.
type projectLock struct {
	f *os.File
}

// acquireProjectLock takes the project's server lock, or fails with an error
// naming the process that holds it. It is released by Close, normally via defer
// where it is acquired.
func acquireProjectLock(dir string) (*projectLock, error) {
	lockPath := filepath.Join(dir, ".ogcode", "server.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open project lock: %w", err)
	}
	if err := tryLockFile(f); err != nil {
		pid := readLockPID(f)
		_ = f.Close()
		return nil, heldLockError(dir, pid)
	}
	lock := &projectLock{f: f}
	lock.write()
	return lock, nil
}

// Close releases the lock. The file itself is left in place: removing it would
// race a second process that already opened the same inode.
func (l *projectLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	unlockErr := unlockFile(l.f)
	closeErr := l.f.Close()
	l.f = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

// write replaces the file's contents with this process's pid. Failures are
// deliberately silent: the lock is already held and the contents only improve
// the refusal message a second start prints.
func (l *projectLock) write() {
	if l == nil || l.f == nil {
		return
	}
	content := fmt.Sprintf("pid %d\n", os.Getpid())
	if err := l.f.Truncate(0); err != nil {
		return
	}
	if _, err := l.f.Seek(0, io.SeekStart); err != nil {
		return
	}
	if _, err := l.f.WriteString(content); err != nil {
		return
	}
	_ = l.f.Sync()
}

// readLockPID reads the holding process's pid back out of a refused lockfile.
// A server's file carries a second "port N" line, which is ignored here.
func readLockPID(f *os.File) int {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0
	}
	data, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "pid" {
			continue
		}
		if n, err := strconv.Atoi(fields[1]); err == nil {
			return n
		}
	}
	return 0
}

func heldLockError(dir string, pid int) error {
	if pid > 0 {
		return fmt.Errorf("ogcode is already running for this project (pid %d); stop it there before opening the same project again", pid)
	}
	return fmt.Errorf("ogcode is already running for this project (%s); stop it before opening the same project again", dir)
}
