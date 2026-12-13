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

// setNumber writes an integer field (a tab id after it is mapped back).
func (f frame) setNumber(key string, value int64) {
	f[key] = json.RawMessage(strconv.FormatInt(value, 10))
}

// number reads an integer field, false when absent or not a whole number.
func (f frame) number(key string) (int64, bool) {
	return numberValue(f[key])
}

// numberValue decodes one JSON number as an int64 (a whole-valued float too).
// "null" is never a number: it must not read as tab id 0 (the extension's
// "no tab" sentinel), so it reports false like every other non-number.
func numberValue(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, true
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil || f != float64(int64(f)) {
		return 0, false
	}
	return int64(f), true
}

// protocolNumber normalises a hello protocol revision; an absent field reads
// as 0 (unknown), which the project leg accepts as a legacy hello.
func protocolNumber(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0
	}
	switch x := v.(type) {
	case float64:
		// Mirror numberValue's strictness: 1.9 is not protocol 1.
		if x != float64(int64(x)) {
			return 0
		}
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	default:
		return 0
	}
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
