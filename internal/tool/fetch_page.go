package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"

	"github.com/prasenjeet-symon/ogcode/internal/search"
)

// FetchPageTool retrieves the text content of a URL via the configured search backend.
type FetchPageTool struct {
	Bridge search.Backend
}

func (FetchPageTool) ID() string { return "fetch_page" }
func (FetchPageTool) Description() string {
	return "Fetch a URL and return its readable text content with a Provider line naming the search backend that served it; long pages are truncated at 14,000 characters and the result says so. Call multiple times in parallel for different URLs. Use it for a known URL: web_search returns raw hits for discovery and deep_search returns a synthesised answer."
}
func (FetchPageTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": {
				"type": "string",
				"description": "The URL to fetch"
			}
		},
		"required": ["url"]
	}`)
}

// urlHostForLog returns just the host of rawURL for privacy-safe debug logging:
// the path and query can carry identifying detail the log does not need.
func urlHostForLog(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return ""
}

func (t FetchPageTool) Execute(ctx context.Context, args json.RawMessage, _ Context) (Result, error) {
	var input struct {
		URL string `json:"url"`
	}
	if err := DecodeArgs(args, &input); err != nil {
		return Result{}, fmt.Errorf("parse args: %w", err)
	}
	if input.URL == "" {
		return Result{Output: "url is required"}, nil
	}

	page, err := t.Bridge.FetchPage(ctx, input.URL)
	if err != nil {
		// The bridge name is who was asked first; the server log carries the
		// per-hop story when a fallback chain is wired.
		slog.Debug("fetch_page: url", "host", urlHostForLog(input.URL))
		slog.Info("fetch_page: fetch failed", "provider", t.Bridge.Name(), "err", err)
		return Result{Output: fmt.Sprintf("Fetch failed for %s: %s", input.URL, err)}, nil
	}
	// The stamp on the page is who actually answered — with a fallback chain
	// wired that can differ from the configured provider, and surfacing that
	// difference is the point.
	provider := page.Provider
	if provider == "" {
		provider = t.Bridge.Name()
	}
	slog.Debug("fetch_page: url", "host", urlHostForLog(input.URL))
	slog.Info("fetch_page: page served", "provider", provider, "chars", len(page.Text))

	output := fmt.Sprintf("# %s\nURL: %s\nProvider: %s\n\n%s", page.Title, page.URL, provider, page.Text)
	if page.Truncated {
		output += "\n\n[content truncated at 14,000 characters]"
	}

	return Result{
		Title:  page.Title,
		Output: output,
	}, nil
}
