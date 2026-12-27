package provider

import (
	"bytes"
	"encoding/json"
)

// jsonFieldIsNull reports the last top-level value of name when data is a JSON
// object. ok is false when data is not an object or uses JSON syntax this
// lightweight scan does not handle, so callers can use the decoder fallback.
func jsonFieldIsNull(data []byte, name string) (isNull bool, ok bool) {
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '{' {
		return false, false
	}
	i++
	i = skipJSONSpace(data, i)
	if i < len(data) && data[i] == '}' {
		i++
		return false, skipJSONSpace(data, i) == len(data)
	}
	for {
		if i >= len(data) || data[i] != '"' {
			return false, false
		}
		keyStart := i
		keyEnd, valid := skipJSONString(data, i)
		if !valid {
			return false, false
		}
		matches := false
		if bytes.IndexByte(data[keyStart:keyEnd], '\\') < 0 {
			key := data[keyStart+1 : keyEnd-1]
			matches = len(key) == len(name) && string(key) == name
		} else {
			var key string
			if err := json.Unmarshal(data[keyStart:keyEnd], &key); err != nil {
				return false, false
			}
			matches = key == name
		}
		i = skipJSONSpace(data, keyEnd)
		if i >= len(data) || data[i] != ':' {
			return false, false
		}
		i = skipJSONSpace(data, i+1)
		valueStart := i
		valueEnd, valid := skipJSONValue(data, i, 0)
		if !valid {
			return false, false
		}
		if matches {
			value := data[valueStart:valueEnd]
			isNull = len(value) == 4 && value[0] == 'n' && value[1] == 'u' && value[2] == 'l' && value[3] == 'l'
		}
		i = skipJSONSpace(data, valueEnd)
		if i >= len(data) {
			return false, false
		}
		if data[i] == '}' {
			i++
			return isNull, skipJSONSpace(data, i) == len(data)
		}
		if data[i] != ',' {
			return false, false
		}
		i = skipJSONSpace(data, i+1)
	}
}

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func skipJSONString(data []byte, i int) (int, bool) {
	if i >= len(data) || data[i] != '"' {
		return 0, false
	}
	i++
	for i < len(data) {
		switch c := data[i]; {
		case c == '"':
			return i + 1, true
		case c == '\\':
			i++
			if i >= len(data) {
				return 0, false
			}
			switch data[i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i++
			case 'u':
				if len(data)-i < 5 {
					return 0, false
				}
				for _, digit := range data[i+1 : i+5] {
					if !isHexDigit(digit) {
						return 0, false
					}
				}
				i += 5
			default:
				return 0, false
			}
		case c < 0x20:
			return 0, false
		default:
			i++
		}
	}
	return 0, false
}

func skipJSONValue(data []byte, i, depth int) (int, bool) {
	if depth > 10000 {
		return 0, false
	}
	i = skipJSONSpace(data, i)
	if i >= len(data) {
		return 0, false
	}
	switch data[i] {
	case '{':
		i = skipJSONSpace(data, i+1)
		if i < len(data) && data[i] == '}' {
			return i + 1, true
		}
		for {
			if i >= len(data) || data[i] != '"' {
				return 0, false
			}
			var ok bool
			i, ok = skipJSONString(data, i)
			if !ok {
				return 0, false
			}
			i = skipJSONSpace(data, i)
			if i >= len(data) || data[i] != ':' {
				return 0, false
			}
			i, ok = skipJSONValue(data, i+1, depth+1)
			if !ok {
				return 0, false
			}
			i = skipJSONSpace(data, i)
			if i >= len(data) {
				return 0, false
			}
			if data[i] == '}' {
				return i + 1, true
			}
			if data[i] != ',' {
				return 0, false
			}
			i = skipJSONSpace(data, i+1)
		}
	case '[':
		i = skipJSONSpace(data, i+1)
		if i < len(data) && data[i] == ']' {
			return i + 1, true
		}
		for {
			var ok bool
			i, ok = skipJSONValue(data, i, depth+1)
			if !ok {
				return 0, false
			}
			i = skipJSONSpace(data, i)
			if i >= len(data) {
				return 0, false
			}
			if data[i] == ']' {
				return i + 1, true
			}
			if data[i] != ',' {
				return 0, false
			}
			i = skipJSONSpace(data, i+1)
		}
	case '"':
		return skipJSONString(data, i)
	case 't':
		return skipJSONLiteral(data, i, "true")
	case 'f':
		return skipJSONLiteral(data, i, "false")
	case 'n':
		return skipJSONLiteral(data, i, "null")
	default:
		return skipJSONNumber(data, i)
	}
}

func skipJSONLiteral(data []byte, i int, literal string) (int, bool) {
	if len(data)-i < len(literal) || string(data[i:i+len(literal)]) != literal {
		return 0, false
	}
	return i + len(literal), true
}

func skipJSONNumber(data []byte, i int) (int, bool) {
	if i < len(data) && data[i] == '-' {
		i++
	}
	if i >= len(data) {
		return 0, false
	}
	if data[i] == '0' {
		i++
	} else if data[i] >= '1' && data[i] <= '9' {
		i++
		for i < len(data) && isDigit(data[i]) {
			i++
		}
	} else {
		return 0, false
	}
	if i < len(data) && data[i] == '.' {
		i++
		start := i
		for i < len(data) && isDigit(data[i]) {
			i++
		}
		if i == start {
			return 0, false
		}
	}
	if i < len(data) && (data[i] == 'e' || data[i] == 'E') {
		i++
		if i < len(data) && (data[i] == '+' || data[i] == '-') {
			i++
		}
		start := i
		for i < len(data) && isDigit(data[i]) {
			i++
		}
		if i == start {
			return 0, false
		}
	}
	return i, true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHexDigit(c byte) bool {
	return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
