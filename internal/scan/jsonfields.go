package scan

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
)

const maxJSONDepth = 10000

var (
	sessionHeaderFields = []string{"type", "id", "cwd", "timestamp"}
	entryJSONFields     = []string{"type", "name", "timestamp", "modelId", "message"}
	messageJSONFields   = []string{"model", "role", "content", "usage"}
	usageJSONFields     = []string{"input", "prompt_tokens"}
)

type jsonParser struct {
	data []byte
	pos  int
}

type sessionEntryJSON struct {
	Entry         [5][]byte
	Message       [4][]byte
	Usage         [2][]byte
	MessageObject bool
	UsageObject   bool
}

// scanJSONObject extracts only the requested object fields while validating
// the complete JSON value. Field matching follows encoding/json's struct field
// rules when fold is true (or exact map-key matching when false).
func scanJSONObject(data []byte, names []string, fold bool, out [][]byte) bool {
	parser := jsonParser{data: data}
	parser.skipSpace()
	if !parser.object(0, names, fold, out) {
		return false
	}
	parser.skipSpace()
	return parser.pos == len(data)
}

func (p *jsonParser) skipSpace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *jsonParser) value(depth int, names []string, fold bool, out [][]byte) bool {
	if depth > maxJSONDepth || p.pos >= len(p.data) {
		return false
	}
	switch p.data[p.pos] {
	case '{':
		return p.object(depth, names, fold, out)
	case '[':
		return p.array(depth)
	case '"':
		return p.string()
	case 't':
		return p.literal("true")
	case 'f':
		return p.literal("false")
	case 'n':
		return p.literal("null")
	default:
		return p.number()
	}
}

func (p *jsonParser) object(depth int, names []string, fold bool, out [][]byte) bool {
	if depth > maxJSONDepth {
		return false
	}
	p.pos++
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return true
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return false
		}
		keyStart := p.pos
		if !p.string() {
			return false
		}
		keyEnd := p.pos
		index := -1
		if len(names) != 0 {
			index = jsonFieldIndex(p.data[keyStart:keyEnd], names, fold)
		}
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return false
		}
		p.pos++
		p.skipSpace()
		valueStart := p.pos
		if !p.value(depth+1, nil, false, nil) {
			return false
		}
		if index >= 0 {
			out[index] = p.data[valueStart:p.pos]
		}
		p.skipSpace()
		if p.pos >= len(p.data) {
			return false
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return true
		default:
			return false
		}
	}
}

// scanSessionEntryJSON validates one log entry and captures the message and
// usage fields during the same pass over the line.
func scanSessionEntryJSON(data []byte, out *sessionEntryJSON) bool {
	*out = sessionEntryJSON{}
	p := jsonParser{data: data}
	p.skipSpace()
	if p.pos >= len(data) || data[p.pos] != '{' {
		return false
	}
	p.pos++
	p.skipSpace()
	if p.pos < len(data) && data[p.pos] == '}' {
		p.pos++
		p.skipSpace()
		return p.pos == len(data)
	}
	for {
		p.skipSpace()
		if p.pos >= len(data) || data[p.pos] != '"' {
			return false
		}
		keyStart := p.pos
		if !p.string() {
			return false
		}
		index := jsonFieldIndex(data[keyStart:p.pos], entryJSONFields, true)
		p.skipSpace()
		if p.pos >= len(data) || data[p.pos] != ':' {
			return false
		}
		p.pos++
		p.skipSpace()
		if index == 4 {
			out.Message = [4][]byte{}
			out.Usage = [2][]byte{}
			out.MessageObject = false
			out.UsageObject = false
			out.Entry[4] = nil
			if p.pos < len(data) && data[p.pos] == '{' {
				if !p.messageObject(out) {
					return false
				}
				out.MessageObject = true
			} else if !p.value(1, nil, false, nil) {
				return false
			}
		} else {
			valueStart := p.pos
			if !p.value(1, nil, false, nil) {
				return false
			}
			if index >= 0 {
				out.Entry[index] = data[valueStart:p.pos]
			}
		}
		p.skipSpace()
		if p.pos >= len(data) {
			return false
		}
		switch data[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			p.skipSpace()
			return p.pos == len(data)
		default:
			return false
		}
	}
}

func (p *jsonParser) messageObject(out *sessionEntryJSON) bool {
	p.pos++
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return true
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return false
		}
		keyStart := p.pos
		if !p.string() {
			return false
		}
		index := jsonFieldIndex(p.data[keyStart:p.pos], messageJSONFields, true)
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return false
		}
		p.pos++
		p.skipSpace()
		if index == 3 {
			out.Usage = [2][]byte{}
			out.UsageObject = false
			if p.pos < len(p.data) && p.data[p.pos] == '{' {
				if !p.object(2, usageJSONFields, true, out.Usage[:]) {
					return false
				}
				out.UsageObject = true
			} else if !p.value(2, nil, false, nil) {
				return false
			}
		} else {
			valueStart := p.pos
			if !p.value(2, nil, false, nil) {
				return false
			}
			if index >= 0 {
				out.Message[index] = p.data[valueStart:p.pos]
			}
		}
		p.skipSpace()
		if p.pos >= len(p.data) {
			return false
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return true
		default:
			return false
		}
	}
}

func (p *jsonParser) array(depth int) bool {
	if depth > maxJSONDepth {
		return false
	}
	p.pos++
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return true
	}
	for {
		p.skipSpace()
		if !p.value(depth+1, nil, false, nil) {
			return false
		}
		p.skipSpace()
		if p.pos >= len(p.data) {
			return false
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return true
		default:
			return false
		}
	}
}

func (p *jsonParser) string() bool {
	if p.pos >= len(p.data) || p.data[p.pos] != '"' {
		return false
	}
	p.pos++
	for p.pos < len(p.data) {
		for p.pos+8 <= len(p.data) {
			word := binary.LittleEndian.Uint64(p.data[p.pos:])
			if stringSpecialMask(word) == 0 {
				p.pos += 8
				continue
			}
			break
		}
		if p.pos >= len(p.data) {
			return false
		}
		switch p.data[p.pos] {
		case '"':
			p.pos++
			return true
		case '\\':
			p.pos++
			if p.pos >= len(p.data) {
				return false
			}
			switch p.data[p.pos] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				p.pos++
			case 'u':
				p.pos++
				if p.pos+4 > len(p.data) {
					return false
				}
				for i := 0; i < 4; i++ {
					if !isHexDigit(p.data[p.pos+i]) {
						return false
					}
				}
				p.pos += 4
			default:
				return false
			}
		default:
			if p.data[p.pos] < 0x20 {
				return false
			}
			p.pos++
		}
	}
	return false
}

func stringSpecialMask(word uint64) uint64 {
	const high = uint64(0x8080808080808080)
	less := (word - 0x2020202020202020) & ^word & high
	quote := word ^ 0x2222222222222222
	slash := word ^ 0x5c5c5c5c5c5c5c5c
	return less | hasZeroByte(quote) | hasZeroByte(slash)
}

func hasZeroByte(word uint64) uint64 {
	const high = uint64(0x8080808080808080)
	return (word - 0x0101010101010101) & ^word & high
}

func isHexDigit(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

func (p *jsonParser) literal(want string) bool {
	if len(p.data)-p.pos < len(want) || string(p.data[p.pos:p.pos+len(want)]) != want {
		return false
	}
	p.pos += len(want)
	return true
}

func (p *jsonParser) number() bool {
	if p.pos < len(p.data) && p.data[p.pos] == '-' {
		p.pos++
	}
	if p.pos >= len(p.data) {
		return false
	}
	switch p.data[p.pos] {
	case '0':
		p.pos++
	case '1', '2', '3', '4', '5', '6', '7', '8', '9':
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	default:
		return false
	}
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		p.pos++
		if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
			return false
		}
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
			return false
		}
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	return true
}

func jsonFieldIndex(raw []byte, names []string, fold bool) int {
	key := raw[1 : len(raw)-1]
	if bytes.IndexByte(key, '\\') >= 0 {
		var decoded string
		if json.Unmarshal(raw, &decoded) != nil {
			return -1
		}
		for index, name := range names {
			if decoded == name || fold && strings.EqualFold(decoded, name) {
				return index
			}
		}
		return -1
	}
	for index, name := range names {
		if len(key) != len(name) {
			continue
		}
		if !fold {
			if string(key) == name {
				return index
			}
			continue
		}
		match := true
		for i := range key {
			left, right := key[i], name[i]
			if left == right {
				continue
			}
			if left|0x20 != right|0x20 || left|0x20 < 'a' || left|0x20 > 'z' {
				if left >= 0x80 {
					match = strings.EqualFold(string(key), name)
					break
				}
				match = false
				break
			}
		}
		if match {
			return index
		}
	}
	return -1
}
