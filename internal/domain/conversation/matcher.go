package conversation

import (
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const UnlabeledID = "unlabeled"

type Source string

const (
	SourceProxy       Source = "proxy"
	SourceSessionScan Source = "sessionScan"
	SourceOff         Source = "off"
)

const (
	MatchSourceExplicit                = "explicit"
	MatchSourceSessionExact            = "session-scan-exact"
	MatchSourceSessionHeuristic        = "session-scan-heuristic"
	MatchSourceUnlabeled               = "unlabeled"
	MatchConfidenceExact               = "exact"
	MatchConfidenceHeuristic           = "heuristic"
	MatchConfidenceNone                = "none"
	matchWindow                        = 2 * time.Second
	matchAmbiguityWindow               = 10 * time.Millisecond
	unknownPromptDistance       uint64 = 1 << 62
)

type MatchInput struct {
	ExplicitID   string
	ExplicitName string
	Provider     string
	Model        string
	Timestamp    time.Time
	// PromptTokens retains pointer-based callers. New hot paths can provide
	// value + known to avoid allocating a uint64 solely for this input.
	PromptTokens      *uint64
	PromptTokensValue uint64
	PromptTokensKnown bool
}

type Candidate struct {
	ID               string
	Name             string
	Provider         string
	Model            string
	LastActiveAt     time.Time
	PromptTokensHint *uint64

	// Match-time normalizations cached by NewMatcher. They are unexported so
	// callers cannot make them diverge from the public fields.
	indexed             bool
	normalizedProvider  string
	normalizedModel     string
	normalizedBareModel string
}

type MatchResult struct {
	ID         string
	Name       string
	Source     string
	Confidence string
}

type scoredCandidate struct {
	candidate   *Candidate
	timeDiff    time.Duration
	promptDiff  uint64
	promptKnown bool
}

// topCandidates keeps only the first two candidates in the stable ordering
// consumed by the ambiguity check.
type topCandidates struct {
	best, second         scoredCandidate
	haveBest, haveSecond bool
}

func (t *topCandidates) add(scored scoredCandidate) {
	if !t.haveBest || scoredCandidateLess(scored, t.best) {
		if t.haveBest {
			t.second, t.haveSecond = t.best, true
		}
		t.best, t.haveBest = scored, true
	} else if !t.haveSecond || scoredCandidateLess(scored, t.second) {
		t.second, t.haveSecond = scored, true
	}
}

func (t topCandidates) result() MatchResult {
	if !t.haveBest || t.haveSecond && ambiguous(t.best, t.second) {
		return unlabeled()
	}
	matchSource := MatchSourceSessionHeuristic
	confidence := MatchConfidenceHeuristic
	if t.best.timeDiff == 0 && t.best.promptKnown {
		matchSource = MatchSourceSessionExact
		confidence = MatchConfidenceExact
	}
	return MatchResult{
		ID:         t.best.candidate.ID,
		Name:       t.best.candidate.Name,
		Source:     matchSource,
		Confidence: confidence,
	}
}

type Matcher struct {
	byModel map[string][]Candidate
}

// NewMatcher indexes a stable session snapshot for repeated timestamped lookups.
func NewMatcher(candidates []Candidate) *Matcher {
	matcher := &Matcher{byModel: make(map[string][]Candidate)}
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate.ID) == "" || candidate.LastActiveAt.IsZero() {
			continue
		}
		model := strings.TrimSpace(candidate.Model)
		if model == "" {
			continue
		}
		bareModel := BareModel(model)
		candidate.indexed = true
		candidate.normalizedProvider = NormalizeProvider(candidate.Provider)
		candidate.normalizedModel = model
		candidate.normalizedBareModel = bareModel
		key := bareModel
		if key == "" {
			key = model
		}
		matcher.byModel[key] = append(matcher.byModel[key], candidate)
	}
	for key := range matcher.byModel {
		sort.SliceStable(matcher.byModel[key], func(i, j int) bool {
			return matcher.byModel[key][i].LastActiveAt.Before(matcher.byModel[key][j].LastActiveAt)
		})
	}
	return matcher
}

// Match applies Match to only same-model candidates within its time window.
func (m *Matcher) Match(source Source, input MatchInput) MatchResult {
	if m == nil || source != SourceSessionScan || input.Timestamp.IsZero() || strings.TrimSpace(input.Model) == "" ||
		strings.TrimSpace(input.ExplicitID) != "" && strings.TrimSpace(input.ExplicitID) != UnlabeledID {
		return Match(source, input, nil)
	}
	model := strings.TrimSpace(input.Model)
	key := BareModel(model)
	if key == "" {
		key = model
	}
	candidates := m.byModel[key]
	if len(candidates) == 0 {
		return unlabeled()
	}
	requestBareModel := BareModel(model)
	requestProvider := NormalizeProvider(input.Provider)
	requestPrompt, requestPromptKnown := inputPromptTokens(input)
	from, to := input.Timestamp.Add(-matchWindow), input.Timestamp.Add(matchWindow)
	first := sort.Search(len(candidates), func(i int) bool { return !candidates[i].LastActiveAt.Before(from) })
	last := sort.Search(len(candidates), func(i int) bool { return candidates[i].LastActiveAt.After(to) })
	if first >= last {
		return unlabeled()
	}

	// The snapshot is sorted by LastActiveAt. Expand from the timestamp
	// insertion point instead of scoring every candidate in the two-second
	// window: once two matches exist, a strictly later timestamp cannot enter
	// the ordering consumed by ambiguity detection.
	mid := sort.Search(len(candidates), func(i int) bool {
		return !candidates[i].LastActiveAt.Before(input.Timestamp)
	})
	if mid < first {
		mid = first
	}
	if mid > last {
		mid = last
	}
	left, right := mid-1, mid
	var top topCandidates
	for left >= first || right < last {
		index, diff := left, time.Duration(0)
		if left < first {
			index, diff = right, candidates[right].LastActiveAt.Sub(input.Timestamp)
			right++
		} else if right >= last {
			index, diff = left, input.Timestamp.Sub(candidates[left].LastActiveAt)
			left--
		} else {
			leftDiff := input.Timestamp.Sub(candidates[left].LastActiveAt)
			rightDiff := candidates[right].LastActiveAt.Sub(input.Timestamp)
			if leftDiff <= rightDiff {
				index, diff = left, leftDiff
				left--
			} else {
				index, diff = right, rightDiff
				right++
			}
		}
		if top.haveSecond && diff > top.second.timeDiff {
			break
		}
		candidate := &candidates[index]
		if requestProvider != "" && candidate.normalizedProvider != "" && requestProvider != candidate.normalizedProvider {
			continue
		}
		if candidate.normalizedModel == "" ||
			(model != candidate.normalizedModel && (requestBareModel == "" || requestBareModel != candidate.normalizedBareModel)) {
			continue
		}
		promptDiff, promptKnown := promptDistance(requestPrompt, requestPromptKnown, candidate.PromptTokensHint)
		top.add(scoredCandidate{
			candidate:   candidate,
			timeDiff:    diff,
			promptDiff:  promptDiff,
			promptKnown: promptKnown,
		})
	}
	return top.result()
}

// Match applies the single conversation attribution policy used by both
// request-time logging and Stats-time projection. It never consults the clock;
// callers provide the request row timestamp and a stable session snapshot.
func Match(source Source, input MatchInput, candidates []Candidate) MatchResult {
	if source == SourceOff {
		return unlabeled()
	}
	if id := strings.TrimSpace(input.ExplicitID); id != "" && id != UnlabeledID {
		return MatchResult{
			ID:         id,
			Name:       strings.TrimSpace(input.ExplicitName),
			Source:     MatchSourceExplicit,
			Confidence: MatchConfidenceExact,
		}
	}
	if source != SourceSessionScan {
		return unlabeled()
	}
	if input.Timestamp.IsZero() || strings.TrimSpace(input.Model) == "" {
		return unlabeled()
	}

	requestModel := strings.TrimSpace(input.Model)
	requestBareModel := BareModel(requestModel)
	requestProvider := NormalizeProvider(input.Provider)
	requestPrompt, requestPromptKnown := inputPromptTokens(input)
	var top topCandidates
	for index := range candidates {
		candidate := &candidates[index]
		candidateProvider, candidateModel, candidateBareModel := candidate.normalizedProvider, candidate.normalizedModel, candidate.normalizedBareModel
		if !candidate.indexed {
			if strings.TrimSpace(candidate.ID) == "" || candidate.LastActiveAt.IsZero() {
				continue
			}
			candidateProvider = NormalizeProvider(candidate.Provider)
			candidateModel = strings.TrimSpace(candidate.Model)
			candidateBareModel = BareModel(candidateModel)
		}
		if requestProvider != "" && candidateProvider != "" && requestProvider != candidateProvider {
			continue
		}
		if candidateModel == "" || (requestModel != candidateModel && (requestBareModel == "" || requestBareModel != candidateBareModel)) {
			continue
		}
		diff := input.Timestamp.Sub(candidate.LastActiveAt)
		if diff < 0 {
			diff = -diff
		}
		if diff > matchWindow {
			continue
		}
		promptDiff, promptKnown := promptDistance(requestPrompt, requestPromptKnown, candidate.PromptTokensHint)
		scored := scoredCandidate{
			candidate:   candidate,
			timeDiff:    diff,
			promptDiff:  promptDiff,
			promptKnown: promptKnown,
		}
		top.add(scored)
	}
	return top.result()
}

func scoredCandidateLess(left, right scoredCandidate) bool {
	if left.timeDiff != right.timeDiff {
		return left.timeDiff < right.timeDiff
	}
	if left.promptKnown != right.promptKnown {
		return !left.promptKnown
	}
	if left.promptDiff != right.promptDiff {
		return left.promptDiff < right.promptDiff
	}
	return left.candidate.ID < right.candidate.ID
}

func ambiguous(best, second scoredCandidate) bool {
	if best.timeDiff == second.timeDiff && best.promptKnown == second.promptKnown && best.promptDiff == second.promptDiff {
		return true
	}
	if second.timeDiff-best.timeDiff > matchAmbiguityWindow {
		return false
	}
	// A tiny timestamp advantage is not enough to guess between two sessions
	// when prompt hints cannot distinguish them.
	return !best.promptKnown && !second.promptKnown
}

func inputPromptTokens(input MatchInput) (uint64, bool) {
	if input.PromptTokensKnown {
		return input.PromptTokensValue, true
	}
	if input.PromptTokens == nil {
		return 0, false
	}
	return *input.PromptTokens, true
}

func promptDistance(a uint64, aKnown bool, b *uint64) (uint64, bool) {
	if !aKnown || b == nil {
		return unknownPromptDistance, false
	}
	if a > *b {
		return a - *b, true
	}
	return *b - a, true
}

// NormalizeProvider trims the provider identity at the matcher boundary.
func NormalizeProvider(provider string) string {
	return strings.TrimSpace(provider)
}

// BareModel returns the model identifier without supplier/channel prefixes.
// Gateway routes use profile/channel/model while pi session JSONL commonly
// stores only the last model component.
func BareModel(model string) string {
	model = strings.Trim(strings.TrimSpace(model), "/")
	if idx := strings.LastIndexByte(model, '/'); idx >= 0 {
		return model[idx+1:]
	}
	return model
}

// SanitizeDisplayName decodes the wire representation once at the display
// boundary and removes control characters that could break log/UI rows.
func SanitizeDisplayName(raw string) string {
	if raw == "" {
		return ""
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || !utf8.ValidString(decoded) {
		decoded = raw
	}
	decoded = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(decoded)
	return strings.TrimSpace(decoded)
}

func unlabeled() MatchResult {
	return MatchResult{ID: UnlabeledID, Source: MatchSourceUnlabeled, Confidence: MatchConfidenceNone}
}
