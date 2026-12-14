package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/search"
)

// WebSearchTool searches the web via the configured search backend and returns a markdown list of results.
type WebSearchTool struct {
	Bridge search.Backend
}

func (WebSearchTool) ID() string { return "web_search" }
func (WebSearchTool) Description() string {
	return "Search the web for information. Returns titles, URLs, and snippets for the top results, with a Provider line naming the search backend that actually served them (a fallback chain may pick a different one than the configured default). Call multiple times in parallel for different sub-queries. For a synthesised answer use deep_search instead, and fetch_page to read a known URL."
}
func (WebSearchTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "The search query"
			},
			"limit": {
				"type": "integer",
				"description": "Maximum number of results to return (1–15, default 8; values above 15 fall back to the default 8)"
			}
		},
		"required": ["query"]
	}`)
}

func (t WebSearchTool) Execute(ctx context.Context, args json.RawMessage, _ Context) (Result, error) {
	var input struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := DecodeArgs(args, &input); err != nil {
		return Result{}, fmt.Errorf("parse args: %w", err)
	}
	if input.Limit <= 0 || input.Limit > 15 {
		input.Limit = 8
	}

	results, err := t.Bridge.Search(ctx, input.Query, input.Limit)
	if err != nil {
		// The bridge name is who was asked first; the server log carries the
		// per-hop story when a fallback chain is wired.
		slog.Debug("web_search: query", "queryLen", len(input.Query))
		slog.Info("web_search: search failed", "provider", t.Bridge.Name(), "err", err)
		return Result{Output: fmt.Sprintf("Search failed: %s", err)}, nil
	}
	if len(results) == 0 {
		slog.Info("web_search: no results", "provider", t.Bridge.Name())
		return Result{Title: input.Query, Output: "No results found."}, nil
	}

	// The stamp on the results is who actually answered — with a fallback chain
	// wired that can differ from the configured provider, and surfacing that
	// difference is the point.
	provider := results[0].Provider
	if provider == "" {
		provider = t.Bridge.Name()
	}
	slog.Debug("web_search: query", "queryLen", len(input.Query))
	slog.Info("web_search: results served", "provider", provider, "count", len(results))

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Search results for: %s\nProvider: %s\n\n", input.Query, provider))
	for i, r := range results {
		sb.WriteString(fmt.Sprintf("%d. **%s**\n   URL: %s\n   %s\n\n", i+1, r.Title, r.URL, r.Snippet))
	}

	return Result{
		Title:  input.Query,
		Output: sb.String(),
	}, nil
}
