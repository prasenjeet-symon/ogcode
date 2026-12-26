package agent

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/session"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// openAssetResultText is the tool-result phrase that marks a latex_to_pdf
// call which actually produced its PDF. It is the tool's own success output
// opening; a compile failure answers with a different sentence and leaves
// any stale PDF untouched, so the phrase — not the call's mere success —
// is what qualifies the output as generated this turn.
const openAssetResultText = "PDF generated successfully:"

// openAssetTracker records the renderable assets one turn produced, so the
// turn can open each finished one in the side Browser panel at turn end.
//
// The turn's own work is the signal, in two shapes:
//
//   - a NEW renderable file anywhere under the session dir (write, or bash
//     building one: "did not exist at turn start") — the common code case,
//     editing the app's own HTML, is an existing file and never qualifies;
//   - ANY tool-finished renderable file under <dir>/public/ — that folder
//     is this turn's output shelf, where rewriting the deliverable the user
//     meant to look at is exactly the asset to show. latex_to_pdf output
//     always qualifies: the tool only writes it on a successful compile,
//     so its result phrase marks a fresh PDF wherever it landed.
//
// The snapshot is taken at turn start before the first step runs; the
// candidate set is resolved at turn end, so a file written, revised and
// finished in one turn opens once, in its finished state, and a file that
// existed at turn start and was merely edited outside public/ never opens.
//
// The tracker opens nothing itself: openAssetsTurn (below) copies anything
// outside public/ into it and hands the final URLs to the server's
// BrowserOpenAsset closure, which forces the built-in pane. Nil closure
// (CLI, tests) leaves the feature off entirely.
type openAssetTracker struct {
	// preExisting is every renderable path under the session dir (absolute,
	// slash-cleaned) at turn start.
	preExisting map[string]bool
	// touched names renderable files a successful mutating call finished
	// this turn: write/edit targets and latex_to_pdf outputs.
	touched map[string]bool
	// enabled is false when the turn cannot open assets at all (no closure,
	// a non-build agent, or a session outside the project): the snapshot
	// walk is skipped rather than recorded for nobody.
	enabled bool
}

// snapshotRenderableAssets walks root and returns the absolute path of every
// regular file whose extension a browser tab can render (tool.RenderableExt),
// dotfiles and dot-directories skipped like the Artifacts page skips them.
// Build artifacts (node_modules/, web/dist/, …) are walked too — a generated
// asset can land in a build output dir — but only files a mutating call
// touched qualify downstream, so the walk's breadth costs a stat per file,
// never a tab. A missing root snapshots empty.
func snapshotRenderableAssets(root string) map[string]bool {
	found := map[string]bool{}
	if root == "" {
		return found
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && d.Type().IsRegular() && tool.RenderableExt(filepath.Ext(name)) {
			found[filepath.ToSlash(path)] = true
		}
		return nil
	})
	return found
}

// newOpenAssetTracker snapshots the session dir for a turn that may open
// assets. enabled=false returns an inert tracker (no walk, no records).
func newOpenAssetTracker(enabled bool, workDir string) *openAssetTracker {
	tr := &openAssetTracker{touched: map[string]bool{}, enabled: enabled}
	if enabled {
		tr.preExisting = snapshotRenderableAssets(workDir)
	}
	return tr
}

// observe folds one finished tool call into the turn's candidate set. Only a
// successful call counts: err is the loop's tool error, and a Result-shaped
// refusal carries no touched path, so both simply record nothing. It rides
// the same post-exec pass readPressure/stepCheck observe in
// executeReadyToolCalls, so ordering with same-file calls is already
// settled by the time it runs.
func (tr *openAssetTracker) observe(name string, input json.RawMessage, result *tool.Result, workDir string, err error) {
	if tr == nil || !tr.enabled || err != nil || result == nil {
		return
	}
	switch name {
	case "write", "edit":
		var args struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(input, &args) != nil || strings.TrimSpace(args.Path) == "" {
			return
		}
		if !tool.RenderableExt(filepath.Ext(args.Path)) {
			return
		}
		path := args.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(workDir, path)
		}
		tr.touched[filepath.ToSlash(filepath.Clean(path))] = false
	case "latex_to_pdf":
		if !strings.HasPrefix(result.Output, openAssetResultText) {
			return
		}
		path := latexOutputPath(result.Output, workDir)
		if path != "" {
			// Touched outranks pre-existing: a recompiled PDF may overwrite
			// last turn's output.pdf, and it is still this turn's asset.
			tr.touched[path] = true
		}
	}
}

// latexOutputPath reads the generated PDF's absolute path back out of
// latex_to_pdf's success sentence ("PDF generated successfully: <path>
// (<size>)"). The path is the text between the phrase and the final
// " (<size>)" suffix; a pathless or clipped sentence yields "".
func latexOutputPath(output, workDir string) string {
	rest := strings.TrimPrefix(output, openAssetResultText)
	if rest == output {
		return ""
	}
	if i := strings.LastIndex(rest, " ("); i > 0 {
		rest = rest[:i]
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return ""
	}
	if !filepath.IsAbs(rest) {
		rest = filepath.Join(workDir, rest)
	}
	return filepath.ToSlash(filepath.Clean(rest))
}

// candidates resolves the turn's touched set against the turn-start
// snapshot and the public/ shelf, in the order they should open (path
// order, so the tab strip is stable): every touched file under public/,
// every touched file that did not exist at turn start, and every
// latex_to_pdf output (recorded touched=true). Touched-but-pre-existing
// files outside public/ — the app's own HTML being edited — are excluded.
func (tr *openAssetTracker) candidates(workDir string) []string {
	if tr == nil || !tr.enabled {
		return nil
	}
	publicDir := filepath.ToSlash(filepath.Join(workDir, "public")) + "/"
	var out []string
	for path, always := range tr.touched {
		switch {
		case always:
			out = append(out, path)
		case strings.HasPrefix(path, publicDir):
			out = append(out, path)
		case !tr.preExisting[path]:
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// stageAssetForPublic returns the slash path, relative to public/, at which
// src is served. A file already under public/ serves at its own relative
// path. Any other file is copied in under its base name — or, when that name
// is taken by a different file, under "<stem>-2<ext>", "-3", … — so opening
// an asset never overwrites a deliverable already on the shelf. It returns
// "" (and copies nothing) when src has vanished or cannot be read.
func stageAssetForPublic(workDir, src string) string {
	publicDir := filepath.Join(workDir, "public")
	if rel, err := filepath.Rel(publicDir, filepath.FromSlash(src)); err == nil &&
		rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if _, err := os.Stat(src); err != nil {
			return ""
		}
		return filepath.ToSlash(rel)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return ""
	}
	base := filepath.Base(src)
	stem, ext := strings.TrimSuffix(base, filepath.Ext(base)), filepath.Ext(base)
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name = stem + "-" + strconv.Itoa(n) + ext
		}
		dst := filepath.Join(publicDir, name)
		if existing, err := os.ReadFile(dst); err == nil {
			if string(existing) == string(data) {
				return filepath.ToSlash(name) // identical bytes already staged
			}
			continue // taken by a different file: try the next suffix
		}
		if err := os.MkdirAll(publicDir, 0o755); err != nil {
			slog.Debug("open assets: stage into public/", "path", src, "err", err)
			return ""
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			slog.Debug("open assets: stage into public/", "path", src, "err", err)
			return ""
		}
		return filepath.ToSlash(name)
	}
}

// openAssetsTurn is the turn-end opener: it resolves the turn's candidates,
// stages each outside public/ into the shelf, and hands the finished
// /public/<rel> paths to the server's BrowserOpenAsset closure, which opens
// them in new tabs of this session's built-in Browser panel. It runs once on
// the turn-end defer beside recordDeepSearches, and failure
// anywhere — a vanished file, a copy that cannot land, a pane that refuses
// — is logged and skipped, never fatal to the turn.
func (lr *LoopRunner) openAssetsTurn(agentID string, sessionID session.SessionID, tr *openAssetTracker, workDir string) {
	if lr.BrowserOpenAsset == nil || tr == nil || !tr.enabled || agentID != "build" {
		return
	}
	// A session working outside the project (a task worktree) opens nothing:
	// its public/ is a second checkout's shelf, not the project's.
	if lr.Store != nil {
		if sess, err := lr.Store.Get(sessionID); err == nil && sess != nil &&
			outsideProjectDir(lr.Dir, sess.Directory) {
			return
		}
	}
	cands := tr.candidates(workDir)
	if len(cands) == 0 {
		return
	}
	rels := make([]string, 0, len(cands))
	for _, src := range cands {
		if rel := stageAssetForPublic(workDir, src); rel != "" {
			rels = append(rels, rel)
		}
	}
	if len(rels) == 0 {
		return
	}
	// Candidates sort by source path, but tabs should open in public-path
	// order: a staged copy's shelf name need not sort where its source did.
	sort.Strings(rels)
	lr.BrowserOpenAsset(sessionID, rels)
}
