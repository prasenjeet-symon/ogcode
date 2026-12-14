package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/docindex"
)

// SubmitDocIndexTool allows the index agent to store semantic page labels.
type SubmitDocIndexTool struct {
	Store *docindex.Store
}

// NewSubmitDocIndexTool creates a new SubmitDocIndexTool.
func NewSubmitDocIndexTool(store *docindex.Store) SubmitDocIndexTool {
	return SubmitDocIndexTool{Store: store}
}

// MaxLabelsPerPage is the ceiling on the labels the index agent may attach to a
// single page — the one limit on label production. It exists only to stop a
// runaway model filling the store with near-duplicates; the agent is asked for
// every distinct topic the page supports, and a well-indexed page sits far
// below this. Every mention of it (the tool description, the JSON schema, the
// project map's textLabelCap) is derived from this constant, so a change here
// cannot leave one of them behind.
const MaxLabelsPerPage = 30

func (SubmitDocIndexTool) ID() string { return "submit_doc_index" }

func (SubmitDocIndexTool) Description() string {
	return fmt.Sprintf(`Submit semantic page labels for an indexed document (PDF, DOCX, or text/code file).

Call this tool once you have analyzed a page's keyword corpus and determined
its labels — every distinct topic the content supports, up to %d per page
(a call carrying more than %d labels for one page is refused). Submissions
may be partial: send one chunk of pages per call (for example one page at a
time) and repeat until every page has been submitted — do not skip any page
in the end, but no single call must carry them all.

Parameters:
- doc_path: absolute path to the document being indexed (the pdf_index/
  docx_index 'path' spelling is also accepted)
- pages: array of {page_num, labels} objects — one chunk of pages per call; repeat calls until every page is submitted

pages and labels are native arrays, not JSON strings containing arrays.
Send for example:
- \"pages\": [{\"page_num\": 1, \"labels\": [\"topic\"]}, {\"page_num\": 2, \"labels\": []}];
- \"labels\": [\"auth\", \"indexing\"] per page.
Never send \"pages\": \"[{...}]\" or \"labels\": \"[\\\"topic\\\"]\" — pass the array itself.`, MaxLabelsPerPage, MaxLabelsPerPage)
}

func (SubmitDocIndexTool) Parameters() json.RawMessage {
	// Built with the constant rather than a literal, so the advertised ceiling
	// cannot drift from the one the agent is told about in Description.
	return json.RawMessage(fmt.Sprintf(`{
		"type": "object",
		"required": ["doc_path", "pages"],
		"properties": {
			"doc_path": {
				"type": "string",
				"description": "Absolute path to the document being indexed. This canonical name is preferred; the sibling index tools' 'path' spelling is also accepted when it is the only path given."
			},
			"pages": {
				"type": "array",
				"description": "Array of page label objects, one per page",
				"items": {
					"type": "object",
					"required": ["page_num", "labels"],
					"properties": {
						"page_num": {
							"type": "integer",
							"description": "1-based page number"
						},
						"labels": {
							"type": "array",
							"description": "Semantic labels for this page — every distinct topic the content supports, up to %d",
							"maxItems": %d,
							"items": {"type": "string"}
						}
					}
				}
			}
		}
	}`, MaxLabelsPerPage, MaxLabelsPerPage))
}

func (t SubmitDocIndexTool) Execute(_ context.Context, args json.RawMessage, _ Context) (Result, error) {
	var params struct {
		DocPath string `json:"doc_path"`
		Path    string `json:"path"`
		Pages   []struct {
			PageNum int      `json:"page_num"`
			Labels  []string `json:"labels"`
		} `json:"pages"`
	}
	if err := DecodeArgs(args, &params); err != nil {
		if bad := stringifiedArrayFields(args); len(bad) > 0 {
			return Result{}, fmt.Errorf("parse submit_doc_index args: %w — array params must be native arrays, not JSON strings holding arrays. Send \"pages\": [{\"page_num\": 1, \"labels\": [\"topic\"]}] and \"labels\": [\"topic\"], not \"pages\": \"[{...}]\" or \"labels\": \"[\\\"topic\\\"]\"", err)
		}
		return Result{}, fmt.Errorf("parse submit_doc_index args: %w", err)
	}
	// Parameter-name drift across the indexed-document tools: this tool's
	// canonical name is doc_path, but the pdf_index and docx_index siblings take
	// `path`. Accept the sibling spelling as a fallback — the canonical name
	// preferred when both arrive, and existing callers unchanged.
	if params.DocPath == "" {
		params.DocPath = params.Path
	}
	if params.DocPath == "" {
		return Result{Title: "Submit Doc Index", Output: "doc_path is required"}, nil
	}
	if len(params.Pages) == 0 {
		return Result{Title: "Submit Doc Index", Output: "pages array is empty"}, nil
	}
	// Pages are 1-based pseudo-pages, so a page 0 (or a negative number) is a
	// hallucination that must never reach the store: docx_index would advertise
	// it and read_docx_page would refuse it. Every page is checked before
	// anything is written, so a rejected call leaves the store untouched. Pages
	// above the document's total are NOT checked here — one call carries only its
	// own chunk of pages, and the rest may belong to a sibling batch.
	for _, p := range params.Pages {
		if len(p.Labels) > MaxLabelsPerPage {
			return Result{
				Title:  "Submit Doc Index",
				Output: fmt.Sprintf("page %d carries %d labels — the ceiling is %d per page; send at most %d distinct topics for one page", p.PageNum, len(p.Labels), MaxLabelsPerPage, MaxLabelsPerPage),
			}, nil
		}
		if p.PageNum < 1 {
			return Result{
				Title:  "Submit Doc Index",
				Output: fmt.Sprintf("page_num must be >= 1 (got %d); pages are 1-based pseudo-pages", p.PageNum),
			}, nil
		}
	}

	var updated int
	now := time.Now().UnixMilli()
	// Record the file's modification time with its rows, so a later incremental
	// run can tell this file from a rewritten one. A stat that fails leaves 0,
	// which reads as stale and simply costs one re-index rather than hiding an
	// edit.
	var modTime int64
	if info, err := os.Stat(params.DocPath); err == nil {
		modTime = info.ModTime().UnixMilli()
	}
	for _, p := range params.Pages {
		labels := p.Labels
		if labels == nil {
			labels = []string{}
		}
		// Upsert so labels are saved even if the row was never pre-registered.
		if err := t.Store.Upsert(&docindex.PageEntry{
			DocPath:   params.DocPath,
			PageNum:   p.PageNum,
			Labels:    labels,
			IndexedAt: now,
			ModTime:   modTime,
		}); err != nil {
			return Result{}, fmt.Errorf("upsert labels for page %d: %w", p.PageNum, err)
		}
		updated++
	}

	return Result{
		Title:  "Submit Doc Index",
		Output: fmt.Sprintf("Updated labels for %d pages of %s", updated, params.DocPath),
	}, nil
}
