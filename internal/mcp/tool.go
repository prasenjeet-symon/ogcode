package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// tempImageDirs holds every directory writeMCPImageToTemp has created, so the
// owning Manager can remove them all at Close. Image files must outlive their
// Execute call (the agent reads them with view_image later in the turn), so they
// cannot be removed with a per-call defer; instead they are swept at process
// shutdown, when no further view_image call can need them. Guarded by
// tempImageMu because a turn may run several MCP tools concurrently.
var (
	tempImageMu   sync.Mutex
	tempImageDirs []string
)

// newMCPTool adapts a discovered MCP tool (t) from server into ogcode's
// tool.ToolDef under the host-side id. The session is captured so Execute can
// call back into the owning server. Parameters serialises the MCP tool's
// InputSchema (any-typed on the client side) into the json.RawMessage the host
// registry expects; Execute turns each content item in the MCP result into
// text or an image the host can render.
func newMCPTool(id, server string, t *mcp.Tool, session *mcp.ClientSession) tool.ToolDef {
	// Sanitised once, here, rather than on every Parameters() call: the tool list
	// is rebuilt for every request of every turn, and a server like Cal.com
	// contributes 61 schemas to it.
	params, stripped := sanitizeToolSchema(rawToolSchema(t))
	if len(stripped) > 0 {
		slog.Info("mcp: removed schema keywords a model provider may reject",
			"server", server, "tool", id, "keywords", strings.Join(stripped, ","))
	}
	return mcpTool{
		id:         id,
		server:     server,
		serverDesc: serverDescription(session),
		spec:       t,
		session:    session,
		params:     params,
		stripped:   stripped,
	}
}

// maxServerDescriptionChars caps the handshake text captured per MCP server so
// a server that returns multi-kilobyte instructions cannot bloat the intent
// router's catalogue.
const maxServerDescriptionChars = 400

// maxToolDescriptionRunes caps an external MCP tool's description as offered
// to a model. A server that returns a multi-kilobyte description otherwise
// ships it verbatim on every request of every turn; the cap is rune-safe and
// marks truncation with an ellipsis.
const maxToolDescriptionRunes = 4000

// capToolDescription truncates s to at most maxToolDescriptionRunes runes,
// rune-safe, appending an ellipsis marker when it cuts.
func capToolDescription(s string) string {
	if utf8.RuneCountInString(s) <= maxToolDescriptionRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:maxToolDescriptionRunes])) + "…"
}

// serverDescription extracts a compact human-readable summary of an MCP server
// from its initialize handshake (ServerInfo.Title, ServerInfo.Description, and
// Instructions). Returns "" when the session is nil or the server advertised
// no descriptive metadata.
func serverDescription(session *mcp.ClientSession) string {
	if session == nil {
		return ""
	}
	init := session.InitializeResult()
	if init == nil {
		return ""
	}
	var parts []string
	if info := init.ServerInfo; info != nil {
		title := strings.TrimSpace(info.Title)
		if title == "" {
			title = strings.TrimSpace(info.Name)
		}
		desc := strings.TrimSpace(info.Description)
		switch {
		case title != "" && desc != "" && !strings.EqualFold(title, desc):
			parts = append(parts, title+" — "+desc)
		case desc != "":
			parts = append(parts, desc)
		case title != "":
			parts = append(parts, title)
		}
	}
	if instr := strings.TrimSpace(init.Instructions); instr != "" {
		// Collapse whitespace so multi-line instructions fit on one compact line.
		instr = strings.Join(strings.Fields(instr), " ")
		parts = append(parts, instr)
	}
	out := strings.Join(parts, ". ")
	if len(out) > maxServerDescriptionChars {
		out = strings.TrimSpace(out[:maxServerDescriptionChars]) + "…"
	}
	return out
}

// rawToolSchema serialises an MCP tool's InputSchema. The SDK stores it as any
// (unmarshalled into map[string]any on the client side), so it is re-marshalled
// to get stable JSON. A nil or malformed schema yields an empty object so the
// tool is still callable.
func rawToolSchema(t *mcp.Tool) json.RawMessage {
	if t == nil || t.InputSchema == nil {
		return json.RawMessage("{}")
	}
	b, err := json.Marshal(t.InputSchema)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// NewTool is the exported constructor for testing: it wraps a live session and
// a discovered tool into a ToolDef the same way Manager does internally.
func NewTool(id, server string, t *mcp.Tool, session *mcp.ClientSession) tool.ToolDef {
	return newMCPTool(id, server, t, session)
}

// mcpTool adapts a single MCP tool discovered from a server into ogcode's
// tool.ToolDef. It is immutable after construction; the live session is held by
// reference so Close on the Manager invalidates all tools at once.
type mcpTool struct {
	id         string
	server     string
	serverDesc string
	spec       *mcp.Tool
	session    *mcp.ClientSession
	// params is the tool's input schema as offered to a model: the server's own
	// schema with provider-hostile keywords removed. Computed at construction.
	params json.RawMessage
	// stripped names the schema keywords sanitization removed from this
	// tool's schema. Description() discloses them so the model knows the
	// offered schema asserts less than the server enforces at call time.
	stripped []string
}

func (mt mcpTool) ID() string { return mt.id }

// Description returns the server's tool description capped at
// maxToolDescriptionRunes, with disclosures appended when they apply:
// schema constraints sanitization stripped, and an empty/fallback schema.
func (mt mcpTool) Description() string {
	desc := ""
	if mt.spec != nil {
		desc = mt.spec.Description
	}
	desc = capToolDescription(desc)
	var notes []string
	if len(mt.stripped) > 0 {
		notes = append(notes, "(some schema constraints omitted by provider sanitization: "+strings.Join(mt.stripped, ", ")+")")
	}
	if len(mt.Parameters()) == 0 || string(mt.Parameters()) == "{}" {
		notes = append(notes, "(parameters per server schema; see tool definition)")
	}
	if len(notes) == 0 {
		return desc
	}
	if desc == "" {
		return strings.Join(notes, " ")
	}
	return desc + " " + strings.Join(notes, " ")
}
func (mt mcpTool) MCPServer() string            { return mt.server }
func (mt mcpTool) MCPServerDescription() string { return mt.serverDesc }
func (mt mcpTool) MCPToolName() string {
	if mt.spec != nil && mt.spec.Name != "" {
		return mt.spec.Name
	}
	return mt.id
}

// Parameters returns the input schema the host's tool registry hands to the
// model — sanitised at construction, see newMCPTool. Empty only for a tool
// built outside that constructor, which falls back to an empty object so the
// tool stays callable.
func (mt mcpTool) Parameters() json.RawMessage {
	if len(mt.params) == 0 {
		return json.RawMessage("{}")
	}
	return mt.params
}

// Execute calls the MCP tool and renders its result content into the host's
// tool.Result. Text content is concatenated with separators; image content is
// written to a temporary file and the agent is told the path so it can inspect
// the image on demand with the view_image tool — the bytes are never inlined
// into the model context (which would re-send a large base64 blob on every
// subsequent step of the turn). The first image wins; if a tool returns
// several, the rest are reported by count only. Errors from the server
// (IsError) and transport failures both become a Result whose Output carries
// the message and whose Denied flag is false — the host loop treats any
// non-empty Output as a normal completion, and the agent reads the error text.
func (mt mcpTool) Execute(ctx context.Context, input json.RawMessage, _ tool.Context) (tool.Result, error) {
	var args any
	if len(input) > 0 {
		if err := json.Unmarshal(input, &args); err != nil {
			return tool.Result{Output: fmt.Sprintf("invalid arguments: %v", err)}, nil
		}
	}
	out, err := mt.session.CallTool(ctx, &mcp.CallToolParams{Name: mt.spec.Name, Arguments: args})
	if err != nil {
		return tool.Result{Output: fmt.Sprintf("mcp call %q failed: %v", mt.id, err)}, nil
	}
	res := tool.Result{Title: mt.id}
	var parts []string
	if out.IsError {
		parts = append(parts, "[server error]")
	}
	imageCount := 0
	for _, c := range out.Content {
		switch content := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, content.Text)
		case *mcp.ImageContent:
			imageCount++
			if imageCount == 1 {
				if path, perr := writeMCPImageToTemp(content); perr == nil {
					parts = append(parts, fmt.Sprintf(
						"Image exported to %s (%s, %d bytes). Use the view_image tool with this path to inspect it.",
						path, content.MIMEType, len(content.Data)))
				} else {
					parts = append(parts, fmt.Sprintf("Image content received (%s, %d bytes) but could not be written to disk: %v",
						content.MIMEType, len(content.Data), perr))
				}
			} else {
				parts = append(parts, fmt.Sprintf("Additional image %d (%s, %d bytes) not written; only the first image is kept.",
					imageCount, content.MIMEType, len(content.Data)))
			}
		case *mcp.EmbeddedResource:
			if content.Resource != nil && content.Resource.Text != "" {
				parts = append(parts, content.Resource.Text)
			}
		}
	}
	res.Output = strings.Join(parts, "\n")
	res.Output, res.Truncated = tool.TruncateOutput(res.Output, tool.KeepTail)
	return res, nil
}

// writeMCPImageToTemp persists a single MCP image content item to a temporary
// file and returns its path. The file lives under an ogcode-specific temp
// directory so it is easy to find, and the directory is recorded so
// Manager.Close can sweep it (see sweepTempImages). The filename extension is
// derived from the MIME type.
func writeMCPImageToTemp(c *mcp.ImageContent) (string, error) {
	dir, err := os.MkdirTemp("", "ogcode-mcp-image-*")
	if err != nil {
		return "", fmt.Errorf("create temp dir: %w", err)
	}
	ext := mimeExtension(c.MIMEType)
	path := filepath.Join(dir, "export"+ext)
	if err := os.WriteFile(path, c.Data, 0o644); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("write image: %w", err)
	}
	tempImageMu.Lock()
	tempImageDirs = append(tempImageDirs, dir)
	tempImageMu.Unlock()
	return path, nil
}

// sweepTempImages removes every temp directory created for MCP image content.
// It is called from Manager.Close so no image file outlives the process that
// wrote it. Removal is best-effort: a failure is logged, not returned, because
// the remaining files sit in the OS temp dir and cannot block shutdown.
func sweepTempImages() {
	tempImageMu.Lock()
	dirs := tempImageDirs
	tempImageDirs = nil
	tempImageMu.Unlock()
	for _, dir := range dirs {
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("mcp: failed to remove temp image dir", "dir", dir, "err", err)
		}
	}
}

// mimeExtension returns a file extension (with leading dot) for common image
// MIME types, falling back to .bin for the rest.
func mimeExtension(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/bmp":
		return ".bmp"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	default:
		return ".bin"
	}
}
