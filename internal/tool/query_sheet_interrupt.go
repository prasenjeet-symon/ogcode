package tool

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// sheetInterruptEvery is how often an ended query is interrupted again until
// it stops. SQLite drops an interrupt that lands before a statement has
// started running, so one sent at the wrong instant would be lost for good.
const sheetInterruptEvery = 20 * time.Millisecond

// errSheetNoInterrupt reports a driver connection this file cannot interrupt.
var errSheetNoInterrupt = errors.New("the SQLite driver's connection is not laid out as expected")

// sheetInterruptWarning keeps the missing-interrupt warning to one line a run.
var sheetInterruptWarning sync.Once

// sheetInterrupter returns a function that stops whatever statement is running
// on conn, as sqlite3_interrupt does.
//
// The driver interrupts a connection when a query's context ends, but only
// until the query has returned its first row. After that every step runs to
// its own end, however long that takes, and database/sql can only wait for it.
// That is still so in the driver's v1.64, where reading a row watches the
// context only while it waits for a lock.
//
// The driver exports no interrupt, so this reaches for the two handles its
// connection keeps (the database and the thread state SQLite is called with)
// and makes the call the driver's own interrupt makes, under the same mutex
// the driver takes for it. The field names are the driver's private ones: if
// a release renames them this returns errSheetNoInterrupt, the time limit goes
// back to covering the first row only, and
// TestQuerySheetTimeoutCoversLaterRows fails.
//
// The returned function is used after Raw has returned, which Raw's contract
// forbids. It is safe for as long as the caller keeps conn pinned: the driver
// connection is not closed or handed to anyone else until conn is released,
// and the caller stops interrupting before that.
func sheetInterrupter(conn *sql.Conn) (func(), error) {
	var interrupt func()
	err := conn.Raw(func(driverConn any) error {
		guard, ok := driverConn.(sync.Locker)
		v := reflect.ValueOf(driverConn)
		if !ok || v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
			return errSheetNoInterrupt
		}
		handle, thread := v.Elem().FieldByName("db"), v.Elem().FieldByName("tls")
		if !handle.IsValid() || handle.Kind() != reflect.Uintptr ||
			!thread.IsValid() || thread.Type() != reflect.TypeOf((*libc.TLS)(nil)) {
			return errSheetNoInterrupt
		}
		interrupt = func() {
			// The driver's Close zeroes both fields under this mutex.
			guard.Lock()
			defer guard.Unlock()
			db, tls := uintptr(handle.Uint()), (*libc.TLS)(thread.UnsafePointer())
			if db == 0 || tls == nil {
				return
			}
			sqlite3.Xsqlite3_interrupt(tls, db)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return interrupt, nil
}

// watchSheetQuery interrupts conn once ctx has ended, and keeps doing so until
// stop is called. stop returns only when nothing more will be sent, so no
// interrupt can reach the connection after its caller has moved on, and
// reports whether one was sent.
func watchSheetQuery(ctx context.Context, conn *sql.Conn) (stop func() (interrupted bool)) {
	interrupt, err := sheetInterrupter(conn)
	if err != nil {
		sheetInterruptWarning.Do(func() {
			slog.Warn("query_sheet: the time limit covers a query's first row only", "err", err)
		})
		return func() bool { return false }
	}

	quit, done := make(chan struct{}), make(chan struct{})
	interrupted := false
	go func() {
		defer close(done)
		select {
		case <-quit:
			return
		case <-ctx.Done():
		}
		interrupted = true
		tick := time.NewTicker(sheetInterruptEvery)
		defer tick.Stop()
		for {
			interrupt()
			select {
			case <-quit:
				return
			case <-tick.C:
			}
		}
	}()
	return func() bool {
		close(quit)
		<-done
		return interrupted
	}
}

// settleSheetConn clears the interrupt an ended query leaves on its
// connection. SQLite keeps the mark until the next statement starts, and the
// driver reports a marked connection as unusable: database/sql then throws it
// away, and with it the in-memory workbook it alone holds. Running any
// statement here, before the connection goes back to the pool, is what lets a
// workbook outlive a query that ran out of time.
func settleSheetConn(conn *sql.Conn) {
	if _, err := conn.ExecContext(context.Background(), `SELECT 1`); err != nil {
		// The caller notices a lost workbook on its own and rebuilds it.
		slog.Debug("query_sheet: connection not recovered after an interrupt", "err", err)
	}
}
