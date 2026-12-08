package hub

import (
	"encoding/json"
	"strconv"
)

// frame is one wire message decoded only at the top level. Every value stays
// a json.RawMessage, so rewriting "id" or adding "server" cannot disturb the
// precision or shape of what the project and the extension actually sent.
type frame map[string]json.RawMessage

// decodeFrame reads a text frame and its "type" discriminator. A frame with
// no type is returned with an empty type so the caller can drop it.
func decodeFrame(data []byte) (frame, string, error) {
	var f frame
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, "", err
	}
	var typ string
	if raw, ok := f["type"]; ok {
		_ = json.Unmarshal(raw, &typ)
	}
	return f, typ, nil
}

// text reads a string field, "" when absent or not a string.
func (f frame) text(key string) string {
	raw, ok := f[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// set writes a string field.
func (f frame) set(key, value string) {
	f[key] = json.RawMessage(strconv.Quote(value))
}

// del removes a field the inner leg must not see.
func (f frame) del(key string) {
	delete(f, key)
}

func (f frame) encode() ([]byte, error) {
	return json.Marshal(f)
}

// versionText normalises a hello version for display: the extension sends a
// semver string, older builds sent the bare protocol number.
func versionText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case nil:
		return ""
	default:
		return "" // a version is always a scalar; anything else is malformed
	}
}

// opPrefix is the first 8 characters of a server id, the namespace the hub
// puts in front of every op id it forwards.
func opPrefix(server string) string {
	if len(server) > 8 {
		return server[:8]
	}
	return server
}
