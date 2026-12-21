package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// sanitizeJSON repairs the lenient JSON commonly accepted by Legado's GSON
// parser: // and /* */ comments, trailing commas and UTF-8 BOMs. Strings and
// escapes are preserved verbatim.
func sanitizeJSON(raw []byte) []byte {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var out bytes.Buffer
	out.Grow(len(raw))
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(raw) {
			next := raw[i+1]
			if next == '/' {
				i += 2
				for i < len(raw) && raw[i] != '\n' && raw[i] != '\r' {
					i++
				}
				if i < len(raw) {
					out.WriteByte(raw[i])
				}
				continue
			}
			if next == '*' {
				i += 2
				for i+1 < len(raw) && !(raw[i] == '*' && raw[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		if c == ',' {
			j := i + 1
			for j < len(raw) {
				ws := raw[j]
				if ws == ' ' || ws == '\t' || ws == '\r' || ws == '\n' {
					j++
					continue
				}
				if ws == '/' && j+1 < len(raw) && (raw[j+1] == '/' || raw[j+1] == '*') {
					// Drop commas followed by comments before a closing token;
					// let the normal comment pass handle the comment body.
					break
				}
				if ws == '}' || ws == ']' {
					i = j - 1
					j = -1
				}
				break
			}
			if j == -1 {
				continue
			}
		}
		out.WriteByte(c)
	}
	return bytes.TrimSpace(out.Bytes())
}

// flexibleBool accepts booleans and GSON-style string/number booleans.
type flexibleBool bool

func (f *flexibleBool) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*f = false
		return nil
	}
	if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
		if unquoted, err := strconv.Unquote(text); err == nil {
			text = strings.TrimSpace(unquoted)
		}
	}
	switch strings.ToLower(text) {
	case "", "false", "0", "no", "off":
		*f = false
	case "true", "1", "yes", "on":
		*f = true
	default:
		return fmt.Errorf("无法解析布尔值 %q", string(data))
	}
	return nil
}

// lenientJSONValid reports whether data is valid JSON after sanitizing.
func lenientJSONValid(data []byte) bool {
	return json.Valid(sanitizeJSON(data))
}
