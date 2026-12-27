package scan

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type PiSession struct {
	ID               string  `json:"id"`
	Title            string  `json:"title"`
	LastActiveAt     *string `json:"lastActiveAt,omitempty"`
	Model            *string `json:"model,omitempty"`
	PromptTokensHint *uint64 `json:"promptTokensHint,omitempty"`

	lastActiveTime      time.Time
	lastActiveTimeKnown bool
}

// LastActiveTime returns the parsed activity timestamp. The scan fills the
// cache fields when parsing the file so request and stats paths do not repeat
// time.Parse for every session in an unchanged snapshot.
func (s PiSession) LastActiveTime() (time.Time, bool) {
	if s.lastActiveTimeKnown {
		return s.lastActiveTime, true
	}
	if s.LastActiveAt == nil {
		return time.Time{}, false
	}
	value, err := time.Parse(time.RFC3339Nano, *s.LastActiveAt)
	if err != nil {
		return time.Time{}, false
	}
	return value, true
}

func SessionsDir() string {
	if p := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); p != "" && strings.TrimSpace(p) != "" {
		return strings.TrimSpace(p)
	}
	if p := os.Getenv("PI_AGENT_SESSIONS"); p != "" && strings.TrimSpace(p) != "" {
		return strings.TrimSpace(p)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "/tmp/pi-agent-sessions"
	}
	return filepath.Join(home, ".pi", "agent", "sessions")
}

const sessionScanCacheTTL = 3 * time.Second

var sessionScanCache struct {
	sync.Mutex
	dir        string
	scanned    time.Time
	sessions   map[string]PiSession
	generation uint64
	refreshing bool
}

// Scan returns a fresh snapshot of the Pi session directory.
func Scan() map[string]PiSession {
	return scanDir(SessionsDir())
}

// ScanCached shares a short-lived session snapshot between request handlers.
// An expired snapshot is returned immediately while one background refresh
// updates it, so stats requests never block on a repeat full-directory scan.
func ScanCached() map[string]PiSession {
	dir := SessionsDir()
	sessionScanCache.Lock()
	prepareCachedScanLocked(dir)
	cached := cloneSessions(sessionScanCache.sessions)
	sessionScanCache.Unlock()
	return cached
}

// ScanCachedVersion returns the generation of the cached snapshot without
// copying its map. Callers building derived indexes can reuse them until the
// generation changes.
func ScanCachedVersion() uint64 {
	dir := SessionsDir()
	sessionScanCache.Lock()
	prepareCachedScanLocked(dir)
	version := sessionScanCache.generation
	sessionScanCache.Unlock()
	return version
}

// ScanCachedSnapshot returns a private copy of the cached snapshot together
// with the generation it came from.
func ScanCachedSnapshot() (map[string]PiSession, uint64) {
	dir := SessionsDir()
	sessionScanCache.Lock()
	prepareCachedScanLocked(dir)
	cached := cloneSessions(sessionScanCache.sessions)
	version := sessionScanCache.generation
	sessionScanCache.Unlock()
	return cached, version
}

func prepareCachedScanLocked(dir string) {
	if sessionScanCache.sessions != nil && sessionScanCache.dir == dir {
		if time.Since(sessionScanCache.scanned) >= sessionScanCacheTTL && !sessionScanCache.refreshing {
			sessionScanCache.refreshing = true
			generation := sessionScanCache.generation
			go refreshSessionScan(dir, generation)
		}
		return
	}

	// The first request, or a changed session directory, must establish a
	// snapshot synchronously. Holding the lock prevents concurrent callers from
	// starting duplicate cold scans.
	sessionScanCache.generation++
	sessionScanCache.dir = dir
	sessionScanCache.refreshing = false
	sessionScanCache.sessions = scanDir(dir)
	sessionScanCache.scanned = time.Now()
}

func refreshSessionScan(dir string, generation uint64) {
	sessions := scanDir(dir)
	sessionScanCache.Lock()
	defer sessionScanCache.Unlock()
	if sessionScanCache.dir == dir && sessionScanCache.generation == generation {
		sessionScanCache.sessions = sessions
		sessionScanCache.scanned = time.Now()
		sessionScanCache.refreshing = false
		sessionScanCache.generation++
	}
}

func scanDir(dir string) map[string]PiSession {
	m := map[string]PiSession{}
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || filepath.Ext(path) != ".jsonl" {
			return nil
		}
		if info.Size() > 128*1024*1024 {
			return nil
		}
		sess := parseFile(path)
		if sess != nil {
			m[sess.ID] = *sess
		}
		return nil
	})
	return m
}

func cloneSessions(src map[string]PiSession) map[string]PiSession {
	dst := make(map[string]PiSession, len(src))
	for id, sess := range src {
		dst[id] = sess
	}
	return dst
}

func parseFile(path string) *PiSession {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	if !scanner.Scan() {
		return nil
	}
	var header [4][]byte
	if !scanJSONObject(scanner.Bytes(), sessionHeaderFields, false, header[:]) {
		return nil
	}
	headerType, _ := decodedJSONString(header[0])
	if headerType != "session" {
		return nil
	}
	id, _ := decodedJSONString(header[1])
	if id == "" {
		return nil
	}
	cwd, _ := decodedJSONString(header[2])
	ts, _ := decodedJSONString(header[3])
	title := cwd
	if idx := strings.LastIndex(cwd, "/"); idx >= 0 && idx+1 < len(cwd) {
		title = cwd[idx+1:]
	}
	if title == "" {
		title = id
	}
	var lastActiveBytes []byte
	hasLastActive := ts != ""
	if hasLastActive {
		lastActiveBytes = append(lastActiveBytes, ts...)
	}
	var model string
	hasModel := false
	var promptHint uint64
	hasPromptHint := false
	var firstUserText string
	hasFirstUserText := false
	var usageValue float64
	var scanned sessionEntryJSON
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		scanned = sessionEntryJSON{}
		if !scanSessionEntryJSON(line, &scanned) {
			continue
		}
		entry := &scanned.Entry
		entryType := rawJSON(entry[0])
		switch {
		case rawStringEquals(entryType, "session_info"):
			if name, ok := rawJSONString(rawJSON(entry[1])); ok && strings.TrimSpace(name) != "" {
				n := strings.TrimSpace(name)
				title = truncateRunes(n, 60)
			}
		case rawStringEquals(entryType, "message"):
			if t, greater, ok := greaterJSONString(rawJSON(entry[2]), lastActiveBytes, hasLastActive); ok && greater {
				lastActiveBytes = append(lastActiveBytes[:0], t...)
				hasLastActive = true
			}
			if mid, ok := rawJSONString(rawJSON(entry[3])); ok && mid != "" {
				model = mid
				hasModel = true
				continue
			}
			if !scanned.MessageObject {
				continue
			}
			msg := &scanned.Message
			if mid, ok := rawJSONStringValue(rawJSON(msg[0]), model); ok && mid != "" {
				model = mid
				hasModel = true
			}
			if !hasFirstUserText && rawStringEquals(rawJSON(msg[1]), "user") {
				if txt, ok := scannedContentText(rawJSON(msg[2])); ok {
					txt = strings.TrimSpace(txt)
					if txt != "" {
						txt = truncateRunes(txt, 60)
						txt = sanitizeControlRunes(txt)
						firstUserText = strings.TrimSpace(txt)
						hasFirstUserText = true
					}
				}
			}
			if scanned.UsageObject {
				if input, ok := rawJSONFloatInto(rawJSON(scanned.Usage[0]), &usageValue); ok {
					promptHint = uint64(input)
					hasPromptHint = true
				} else if input, ok := rawJSONFloatInto(rawJSON(scanned.Usage[1]), &usageValue); ok {
					promptHint = uint64(input)
					hasPromptHint = true
				}
			}
		case rawStringEquals(entryType, "model_change"):
			if mid, ok := rawJSONString(rawJSON(entry[3])); ok && mid != "" {
				model = mid
				hasModel = true
			}
		}
	}
	if hasFirstUserText {
		basename := cwd
		if idx := strings.LastIndex(cwd, "/"); idx >= 0 {
			basename = cwd[idx+1:]
		}
		if title == basename || title == "" {
			title = firstUserText
		}
	}
	var lastActivePtr *string
	if hasLastActive {
		value := string(lastActiveBytes)
		lastActivePtr = &value
	}
	var modelPtr *string
	if hasModel {
		value := model
		modelPtr = &value
	}
	var promptHintPtr *uint64
	if hasPromptHint {
		value := promptHint
		promptHintPtr = &value
	}
	session := &PiSession{ID: id, Title: title, LastActiveAt: lastActivePtr, Model: modelPtr, PromptTokensHint: promptHintPtr}
	if lastActivePtr != nil {
		if parsed, err := time.Parse(time.RFC3339Nano, *lastActivePtr); err == nil {
			session.lastActiveTime = parsed
			session.lastActiveTimeKnown = true
		}
	}
	return session
}

type rawJSON []byte

func (r *rawJSON) UnmarshalJSON(data []byte) error {
	*r = data
	return nil
}

func rawJSONString(raw rawJSON) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		return string(raw[1 : len(raw)-1]), true
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func decodedJSONString(raw []byte) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func rawJSONStringValue(raw rawJSON, current string) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		value := raw[1 : len(raw)-1]
		if len(value) == len(current) {
			same := true
			for i := range value {
				if value[i] != current[i] {
					same = false
					break
				}
			}
			if same {
				return current, true
			}
		}
		return string(value), true
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func rawStringEquals(raw rawJSON, want string) bool {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' && bytes.IndexByte(raw, '\\') < 0 {
		return string(raw[1:len(raw)-1]) == want
	}
	value, ok := rawJSONString(raw)
	return ok && value == want
}

func greaterJSONString(raw rawJSON, current []byte, known bool) ([]byte, bool, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return nil, false, false
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		value := raw[1 : len(raw)-1]
		if len(value) == 0 {
			return value, false, true
		}
		return value, !known || bytes.Compare(value, current) > 0, true
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || value == "" {
		return nil, false, err == nil
	}
	return []byte(value), !known || value > string(current), true
}

func rawJSONFloatInto(raw rawJSON, value *float64) (float64, bool) {
	if len(raw) == 0 || (raw[0] != '-' && (raw[0] < '0' || raw[0] > '9')) {
		return 0, false
	}
	*value = 0
	if err := json.Unmarshal(raw, value); err != nil {
		return 0, false
	}
	return *value, true
}

func scannedContentText(raw rawJSON) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	switch raw[0] {
	case '"':
		return rawJSONString(raw)
	case '[':
		var parts []interface{}
		if err := json.Unmarshal(raw, &parts); err != nil {
			return "", false
		}
		var text string
		for _, part := range parts {
			pm, ok := part.(map[string]interface{})
			if !ok || pm["type"] != "text" {
				continue
			}
			value, ok := pm["text"].(string)
			if !ok {
				continue
			}
			if text != "" {
				text += " "
			}
			text += value
		}
		return text, true
	default:
		return "", false
	}
}

func truncateRunes(value string, max int) string {
	count := 0
	for index := range value {
		if count == max {
			return value[:index]
		}
		count++
	}
	return value
}

func sanitizeControlRunes(value string) string {
	index := -1
	for i := 0; i < len(value); i++ {
		if value[i] < 32 {
			index = i
			break
		}
	}
	if index < 0 {
		return value
	}
	bytesValue := []byte(value)
	for i := index; i < len(bytesValue); i++ {
		if bytesValue[i] < 32 {
			bytesValue[i] = ' '
		}
	}
	return string(bytesValue)
}
