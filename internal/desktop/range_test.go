package desktop

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// downloadLargeFile must use parallel Range requests for a server that
// supports them, write every byte at the right offset, and report progress.
func TestDownloadLargeFileUsesRanges(t *testing.T) {
	payload := make([]byte, rangeMinBytes+1024)
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		rg := r.Header.Get("Range")
		if !strings.HasPrefix(rg, "bytes=") {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(rg, "bytes="), "-", 2)
		start, _ := strconv.Atoi(parts[0])
		end := len(payload) - 1
		if len(parts) == 2 && parts[1] != "" {
			if e, err := strconv.Atoi(parts[1]); err == nil && e < end {
				end = e
			}
		}
		if start < 0 || start >= len(payload) || end < start {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		body := payload[start : end+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "archive.zip")
	var steps []int
	if err := downloadLargeFile(context.Background(), srv.URL+"/archive.zip", dest, func(p int) {
		steps = append(steps, p)
	}); err != nil {
		t.Fatalf("downloadLargeFile: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %d bytes, content mismatch", len(got))
	}
	if got := requests.Load(); got < rangeWorkers+1 {
		t.Fatalf("range requests = %d, want at least %d (probe + %d chunks)", got, rangeWorkers+1, rangeWorkers)
	}
	if len(steps) == 0 || steps[len(steps)-1] != 100 {
		t.Fatalf("progress steps = %v, want to end at 100", steps)
	}
}
