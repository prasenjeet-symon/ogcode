package nativehost

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// decodeFileDataReply marshals a dispatch reply the way runWith does and
// reads it back as a filedata reply, so the tests pin the wire shape.
func decodeFileDataReply(t *testing.T, body string) fileDataReplyBody {
	t.Helper()
	raw, err := json.Marshal(dispatch([]byte(body), nil))
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}
	var reply fileDataReplyBody
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatalf("reply is not a filedata reply: %v (%s)", err, raw)
	}
	return reply
}

// A filedata request reads local files back as base64 with a MIME type from
// the extension: this is the Firefox upload path, where the driver layer
// builds File objects from the bytes instead of calling DOM.setFileInputFiles.
func TestFileDataReplyReadsFilesAsBase64WithMIME(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte("hello host"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	page := filepath.Join(dir, "page.html")
	if err := os.WriteFile(page, []byte("<p>hi</p>"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	bin := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(bin, []byte{0, 1, 2}, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	body, _ := json.Marshal(map[string]any{"type": "filedata", "paths": []string{notes, page, bin}})
	reply := decodeFileDataReply(t, string(body))
	if !reply.OK {
		t.Fatalf("filedata reply = %+v, want ok:true", reply)
	}
	if len(reply.Files) != 3 {
		t.Fatalf("got %d files, want 3", len(reply.Files))
	}
	wantType := []string{"text/plain", "text/html", "application/octet-stream"}
	wantBytes := [][]byte{[]byte("hello host"), []byte("<p>hi</p>"), {0, 1, 2}}
	for i, f := range reply.Files {
		if f.Error != "" {
			t.Errorf("file %d (%q): unexpected error %q", i, f.Name, f.Error)
		}
		if f.Type != wantType[i] {
			t.Errorf("file %d type = %q, want %q", i, f.Type, wantType[i])
		}
		data, err := base64.StdEncoding.DecodeString(f.DataB64)
		if err != nil {
			t.Errorf("file %d dataB64 does not decode: %v", i, err)
			continue
		}
		if string(data) != string(wantBytes[i]) {
			t.Errorf("file %d bytes = %q, want %q", i, data, wantBytes[i])
		}
	}
	if reply.Files[0].Name != "notes.txt" || reply.Files[1].Name != "page.html" {
		t.Errorf("names = %q, %q, want the basenames", reply.Files[0].Name, reply.Files[1].Name)
	}
}

// A relative path refuses the whole request — the shape is wrong, so no file
// is read at all — while a missing absolute file is that entry's error and
// the reply stays ok:true with the other files intact.
func TestFileDataRefusesRelativePathsAndReportsMissingFilesPerEntry(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "present.txt")
	if err := os.WriteFile(present, []byte("here"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	missing := filepath.Join(dir, "gone.txt")

	rel, _ := json.Marshal(map[string]any{"type": "filedata", "paths": []string{present, "relative.txt"}})
	reply := decodeFileDataReply(t, string(rel))
	if reply.OK || reply.Error == "" {
		t.Fatalf("relative-path reply = %+v, want ok:false with the reason", reply)
	}

	win, _ := json.Marshal(map[string]any{"type": "filedata", "paths": []string{`C:\Users\me\a.txt`}})
	reply = decodeFileDataReply(t, string(win))
	if !reply.OK {
		t.Fatalf("a drive-letter path must count as absolute; got %+v", reply)
	}
	if len(reply.Files) != 1 || reply.Files[0].Error == "" {
		t.Fatalf("drive-letter entry = %+v, want one per-entry error on this host", reply.Files)
	}

	mix, _ := json.Marshal(map[string]any{"type": "filedata", "paths": []string{missing, present}})
	reply = decodeFileDataReply(t, string(mix))
	if !reply.OK {
		t.Fatalf("mixed reply = %+v, want ok:true (a missing file is per-entry)", reply)
	}
	if len(reply.Files) != 2 {
		t.Fatalf("got %d files, want 2", len(reply.Files))
	}
	if reply.Files[0].Error == "" {
		t.Errorf("missing file entry = %+v, want its error", reply.Files[0])
	}
	if reply.Files[1].Error != "" || reply.Files[1].DataB64 == "" {
		t.Errorf("present file entry = %+v, want its bytes", reply.Files[1])
	}
}

// The count and size caps refuse loudly: zero or eleven paths refuse the
// request whole, and a file past the per-file cap (or a reply past the total
// cap) becomes that entry's error instead of travelling as bytes.
func TestFileDataCapsRefuseOversizedRequestsAndFiles(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(big, make([]byte, maxFileDataFileBytes+1), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"no paths", nil},
		{"eleven paths", func() []string {
			ps := make([]string, maxFileDataFiles+1)
			for i := range ps {
				ps[i] = filepath.Join(dir, fmt.Sprintf("f%d.txt", i))
			}
			return ps
		}()},
	} {
		body, _ := json.Marshal(map[string]any{"type": "filedata", "paths": tc.paths})
		reply := decodeFileDataReply(t, string(body))
		if reply.OK || reply.Error == "" {
			t.Errorf("%s: reply = %+v, want ok:false with the reason", tc.name, reply)
		}
	}

	body, _ := json.Marshal(map[string]any{"type": "filedata", "paths": []string{big}})
	reply := decodeFileDataReply(t, string(body))
	if !reply.OK || len(reply.Files) != 1 || reply.Files[0].Error == "" || reply.Files[0].DataB64 != "" {
		t.Fatalf("oversized-file reply = %+v, want ok:true with one cap error and no bytes", reply)
	}
	if !strings.Contains(reply.Files[0].Error, "cap") {
		t.Errorf("oversized error = %q, want it to name the cap", reply.Files[0].Error)
	}

	// Total cap: three 6 MiB files fit the per-file cap but not the 16 MiB
	// reply cap, so the third one is refused while the first two travel.
	chunk := make([]byte, 6<<20)
	var paths []string
	for i := 0; i < 3; i++ {
		p := filepath.Join(dir, fmt.Sprintf("chunk%d.bin", i))
		if err := os.WriteFile(p, chunk, 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		paths = append(paths, p)
	}
	body, _ = json.Marshal(map[string]any{"type": "filedata", "paths": paths})
	reply = decodeFileDataReply(t, string(body))
	if !reply.OK || len(reply.Files) != 3 {
		t.Fatalf("total-cap reply = ok:%v %d files, want ok:true and 3 entries", reply.OK, len(reply.Files))
	}
	for i := 0; i < 2; i++ {
		if reply.Files[i].Error != "" {
			t.Errorf("chunk %d: unexpected error %q", i, reply.Files[i].Error)
		}
	}
	if reply.Files[2].Error == "" {
		t.Errorf("the third chunk must carry the total-cap error, got %+v", reply.Files[2])
	}
}

// The cap is enforced from the stat size BEFORE any byte is read: a sparse
// file of many GiB is refused in one stat, never allocated or streamed.
func TestFileDataRefusesHugeSparseFileWithoutReading(t *testing.T) {
	dir := t.TempDir()
	huge := filepath.Join(dir, "huge.bin")
	f, err := os.Create(huge)
	if err != nil {
		t.Fatalf("create sparse fixture: %v", err)
	}
	if err := f.Truncate(1 << 40); err != nil {
		f.Close()
		t.Skipf("filesystem cannot hold a 1 TiB sparse file: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close sparse fixture: %v", err)
	}

	body, _ := json.Marshal(map[string]any{"type": "filedata", "paths": []string{huge}})
	reply := decodeFileDataReply(t, string(body))
	if !reply.OK || len(reply.Files) != 1 {
		t.Fatalf("huge-file reply = %+v, want ok:true with one entry", reply)
	}
	if got := reply.Files[0]; got.Error == "" || got.DataB64 != "" || !strings.Contains(got.Error, "cap") {
		t.Fatalf("huge-file entry = %+v, want the per-file cap error and no bytes", got)
	}
}

// The filedata path rule refuses the user's private state — dot-directories
// under the home dir and credential/key files anywhere — including a symlink
// that points into a denied place, while a normal file under home still reads.
func TestFileDataDeniesSensitivePaths(t *testing.T) {
	home := t.TempDir()
	oldHome := fileDataHomeDir
	fileDataHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { fileDataHomeDir = oldHome })

	downloads := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(downloads, 0o700); err != nil {
		t.Fatalf("mkdir Downloads: %v", err)
	}
	allowed := filepath.Join(downloads, "photo.png")
	if err := os.WriteFile(allowed, []byte("png-bytes"), 0o600); err != nil {
		t.Fatalf("write allowed fixture: %v", err)
	}

	body, _ := json.Marshal(map[string]any{"type": "filedata", "paths": []string{allowed}})
	reply := decodeFileDataReply(t, string(body))
	if !reply.OK || len(reply.Files) != 1 || reply.Files[0].Error != "" || reply.Files[0].DataB64 == "" {
		t.Fatalf("a file under home outside a dot-directory must stay readable; got %+v", reply)
	}

	secretDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatalf("mkdir .ssh: %v", err)
	}
	secret := filepath.Join(secretDir, "known_hosts")
	if err := os.WriteFile(secret, []byte("private"), 0o600); err != nil {
		t.Fatalf("write secret fixture: %v", err)
	}
	link := filepath.Join(downloads, "looks-innocent.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	outside := t.TempDir()
	keyFile := filepath.Join(outside, "server.pem")
	if err := os.WriteFile(keyFile, []byte("key"), 0o600); err != nil {
		t.Fatalf("write key fixture: %v", err)
	}

	denied := []string{
		filepath.Join(home, ".ssh", "known_hosts"),
		filepath.Join(home, ".ogcode", "hub-key"),
		filepath.Join(home, ".aws", "credentials"),
		filepath.Join(home, ".gnupg", "pubring.kbx"),
		filepath.Join(home, ".config", "ogcode", "config.json"),
		filepath.Join(home, ".netrc"),
		filepath.Join(home, "Documents", "id_ed25519"),
		filepath.Join(home, "Documents", "server.key"),
		keyFile,
		link,
	}
	body, _ = json.Marshal(map[string]any{"type": "filedata", "paths": denied})
	reply = decodeFileDataReply(t, string(body))
	if !reply.OK || len(reply.Files) != len(denied) {
		t.Fatalf("denied-paths reply = ok:%v %d files, want ok:true and %d entries", reply.OK, len(reply.Files), len(denied))
	}
	for i, f := range reply.Files {
		if f.DataB64 != "" {
			t.Errorf("denied path %q travelled as bytes", denied[i])
		}
		if !strings.Contains(f.Error, "not permitted") {
			t.Errorf("denied path %q error = %q, want a not-permitted refusal", denied[i], f.Error)
		}
	}
}
