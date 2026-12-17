package xstring

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// ModelMatcher resolves an unknown model name to the closest model of a fixed
// catalog by structure rather than by characters. A name is read as
//
//	[vendor/] family-words  version  variant-words  [snapshot]
//	          gpt-image      2.6      flare          -2026-04-21
//
// A candidate must share the first family word (gpt, claude, qwen, ...) and
// the modality words (image, audio, rerank, ...) with the input. Among those,
// the matcher minimizes missing input words, then prefers the same major
// version, then avoids words the caller did not write, then picks the closest
// version: gpt-image-2.5-flare resolves to gpt-image-2.6-flare, not to
// gpt-image-2.
type ModelMatcher struct {
	shapes  []modelShape
	byHead  map[string][]int
	byLower map[string]int
	cache   atomic.Pointer[modelMatchCache]
}

// modelMatchCache is one generation of results. A full generation is replaced
// as a whole, which keeps the cache bounded under concurrent inserts.
type modelMatchCache struct {
	entries sync.Map // input -> modelMatchResult
	size    atomic.Int64
}

type modelMatchResult struct {
	model string
	ok    bool
}

const (
	modelMatchMaxInput   = 256 // longer inputs are not model names
	modelMatchCacheLimit = 4096
)

type modelShape struct {
	name     string
	ns       []string
	head     string
	words    []string // excluding head
	modality string
	version  []int
}

// Snapshot words mark a dated or moving release of the same model.
var modelSnapshotWords = map[string]bool{
	"latest": true, "preview": true, "exp": true, "experimental": true,
	"beta": true, "alpha": true, "snapshot": true, "rc": true,
}

// modelModality maps words that change the endpoint a model serves to their
// modality. Names whose modalities differ are never matched to each other.
var modelModality = map[string]string{
	"image": "image", "images": "image", "imagine": "imagine", "seedream": "seedream",
	"seededit": "seededit", "video": "video", "seedance": "seedance", "audio": "audio",
	"realtime": "realtime", "live": "live", "voice": "voice", "tts": "tts",
	"speech": "speech", "asr": "asr", "transcribe": "transcribe", "transcription": "transcribe",
	"embedding": "embedding", "embeddings": "embedding", "embed": "embedding",
	"rerank": "rerank", "reranker": "rerank", "moderation": "moderation", "ocr": "ocr",
	"omni": "omni", "mt": "mt", "translation": "translation", "translate": "translation",
	"search": "search",
}

// NewModelMatcher builds a matcher over the given catalog.
func NewModelMatcher(models []string) *ModelMatcher {
	m := &ModelMatcher{
		shapes:  make([]modelShape, 0, len(models)),
		byHead:  make(map[string][]int),
		byLower: make(map[string]int, len(models)),
	}
	m.cache.Store(new(modelMatchCache))
	for _, model := range models {
		lower := strings.ToLower(strings.TrimSpace(model))
		ns, chunks := splitModelName(lower)
		shape := parseModelChunks(chunks)
		if shape.head == "" {
			continue
		}
		shape.name, shape.ns = model, ns

		idx := len(m.shapes)
		m.shapes = append(m.shapes, shape)
		m.byHead[shape.head] = append(m.byHead[shape.head], idx)
		if prev, exists := m.byLower[lower]; !exists || model < m.shapes[prev].name {
			m.byLower[lower] = idx
		}
	}
	return m
}

// Match returns the catalog model closest to input, or false when no model of
// the same family and modality exists.
func (m *ModelMatcher) Match(input string) (string, bool) {
	if m == nil || len(input) > modelMatchMaxInput {
		return "", false
	}
	if cached, ok := m.cache.Load().entries.Load(input); ok {
		result := cached.(modelMatchResult)
		return result.model, result.ok
	}
	model, ok := m.match(input)
	m.remember(input, modelMatchResult{model: model, ok: ok})
	return model, ok
}

func (m *ModelMatcher) remember(input string, result modelMatchResult) {
	for {
		cache := m.cache.Load()
		if cache.size.Add(1) <= modelMatchCacheLimit {
			cache.entries.Store(input, result)
			return
		}
		m.cache.CompareAndSwap(cache, new(modelMatchCache))
	}
}

func (m *ModelMatcher) match(input string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(input))
	if idx, ok := m.byLower[lower]; ok {
		return m.shapes[idx].name, true
	}
	ns, chunks := splitModelName(lower)
	// Split a known head glued to a modality word, such as gptaudio. A head the
	// catalog already has keeps its meaning.
	if len(chunks) > 0 && len(m.byHead[leadingLetters(chunks[0])]) == 0 {
		first, lead := chunks[0], leadingLetters(chunks[0])
		for cut := len(lead) - 1; cut >= 3; cut-- {
			if len(m.byHead[lead[:cut]]) > 0 && modelModality[lead[cut:]] != "" {
				chunks = append([]string{first[:cut], first[cut:]}, chunks[1:]...)
				break
			}
		}
	}
	q := parseModelChunks(chunks)
	q.ns = ns
	if best := m.best(&q); best >= 0 {
		return m.shapes[best].name, true
	}
	return "", false
}

func (m *ModelMatcher) best(q *modelShape) int {
	best := -1
	var bestRank modelRank
	for _, idx := range m.byHead[q.head] {
		c := &m.shapes[idx]
		if c.modality != q.modality {
			continue
		}
		rank := rankModelShape(q, c)
		if best < 0 || rank.less(bestRank) || (rank == bestRank && c.name < m.shapes[best].name) {
			best, bestRank = idx, rank
		}
	}
	return best
}

// Version classes, best first.
const (
	versionExact      = iota
	versionUnder      // the input names a prefix such as grok-4, or no version
	versionSameMajor  // gpt-image-2.5 against gpt-image-2.6
	versionOtherMajor // grok-5 against grok-4.7
	versionMissing    // the candidate has no version
)

// modelRank orders candidates; smaller is better.
type modelRank [9]int

func (r modelRank) less(o modelRank) bool {
	return slices.Compare(r[:], o[:]) < 0
}

func rankModelShape(q, c *modelShape) modelRank {
	missing, extra := compareModelWords(q.words, c.words)
	class, distance := versionDistance(q.version, c.version)
	return modelRank{
		missing,
		max(class, versionSameMajor) - versionSameMajor, // same major, then other major, then none
		extra,
		namespaceDistance(q.ns, c.ns),
		class,
		distance,
		-versionPart(c.version, 0), // newer first
		-versionPart(c.version, 1),
		-versionPart(c.version, 2),
	}
}

// compareModelWords counts input words the candidate lacks and candidate
// words the input did not ask for.
func compareModelWords(input, candidate []string) (missing, extra int) {
	for _, w := range input {
		if !slices.Contains(candidate, w) {
			missing++
		}
	}
	for _, w := range candidate {
		if !slices.Contains(input, w) {
			extra++
		}
	}
	return missing, extra
}

func versionDistance(q, c []int) (class, distance int) {
	switch {
	case slices.Equal(q, c):
		return versionExact, 0
	case len(q) < len(c) && slices.Equal(q, c[:len(q)]):
		return versionUnder, 0
	case len(c) == 0:
		return versionMissing, 0
	case q[0] == c[0]:
		return versionSameMajor, absInt(versionPart(q, 1)-versionPart(c, 1))*1000 + absInt(versionPart(q, 2)-versionPart(c, 2))
	default:
		return versionOtherMajor, absInt(q[0] - c[0])
	}
}

func versionPart(v []int, i int) int {
	if i < len(v) {
		return v[i]
	}
	return 0
}

func absInt(v int) int {
	return max(v, -v)
}

func namespaceDistance(q, c []string) int {
	missing, extra := compareModelWords(q, c)
	return missing + extra
}

// splitModelName splits a lower-cased name into its vendor namespace and the
// chunks of the model itself. The namespace ends at the last slash, or at the
// last dot outside a version number as in us.anthropic.claude-sonnet-5-5.
func splitModelName(lower string) (ns, chunks []string) {
	cut := -1
	for i := 0; i < len(lower); i++ {
		if lower[i] == '/' || (lower[i] == '.' && !isVersionDot(lower, i)) {
			cut = i
		}
	}
	if cut < 0 {
		return nil, splitModelChunks(lower)
	}
	return splitModelChunks(lower[:cut]), splitModelChunks(lower[cut+1:])
}

func isVersionDot(s string, i int) bool {
	return i > 0 && i+1 < len(s) && isModelDigit(s[i-1]) && isModelDigit(s[i+1])
}

// parseModelChunks reads head, words and version from the chunks of a name.
func parseModelChunks(chunks []string) modelShape {
	var (
		words       []string
		version     []int
		versionOpen bool // a following "-5" still extends the version (claude-opus-5-5)
		snapshot    bool // numbers after a date or snapshot word are not versions
	)
	addWord := func(word string) {
		versionOpen = false
		if !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	setVersion := func(digits string) bool {
		if version != nil {
			return false
		}
		if version = parseVersionParts(digits); version == nil {
			return false
		}
		versionOpen = strings.IndexByte(digits, '.') < 0
		return true
	}

	for _, chunk := range chunks {
		lead, digits, trail, ok := splitAlnumChunk(chunk)
		switch {
		case !ok:
			if !snapshot {
				addWord(chunk)
			}
		case digits == "":
			if modelSnapshotWords[chunk] {
				snapshot, versionOpen = true, false
				continue
			}
			addWord(chunk)
		case lead == "" && trail == "":
			if snapshot || isSnapshotNumber(digits) {
				snapshot, versionOpen = true, false
				continue
			}
			if setVersion(digits) {
				continue
			}
			if versionOpen && len(version) < 3 && len(digits) <= 2 {
				n, _ := strconv.Atoi(digits)
				version = append(version, n)
				continue
			}
			addWord(digits)
		case snapshot:
			// v1 in claude-...-20261001-v1:0 belongs to the snapshot.
		case lead == "":
			switch {
			// Parameter counts and context markers are words, not versions.
			case trail == "b" || trail == "k" || trail == "m":
				addWord(chunk)
			case len(trail) == 1 && setVersion(digits):
				addWord(trail) // 4o
			default:
				addWord(chunk)
			}
		case trail != "" && (len(lead) == 1 || len(trail) > 1):
			addWord(chunk) // a22b and multi-letter tails stay whole
		default:
			addWord(lead) // qwen3.5, k3, gpt4o
			if !setVersion(digits) {
				addWord(digits)
			}
			if trail != "" {
				addWord(trail)
			}
		}
	}

	for len(version) > 1 && version[len(version)-1] == 0 {
		version = version[:len(version)-1]
	}

	var modality []string
	for _, w := range words {
		if mod, ok := modelModality[w]; ok {
			modality = append(modality, mod)
		}
	}
	slices.Sort(modality)
	modality = slices.Compact(modality)

	shape := modelShape{version: version, modality: strings.Join(modality, ",")}
	if len(words) > 0 {
		shape.head = words[0]
		words = words[1:]
	}
	shape.words = words
	return shape
}

// splitModelChunks splits a lower-cased name on separators. A dot between two
// digits belongs to a version number and does not split.
func splitModelChunks(s string) []string {
	var chunks []string
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isModelLetter(c) || isModelDigit(c) || (c == '.' && isVersionDot(s, i)) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			chunks = append(chunks, s[start:i])
			start = -1
		}
	}
	if start >= 0 {
		chunks = append(chunks, s[start:])
	}
	return chunks
}

// splitAlnumChunk splits "qwen3.5" into ("qwen", "3.5", "") and "4o" into
// ("", "4", "o"). Chunks of any other shape, such as "a22b7", report !ok.
func splitAlnumChunk(chunk string) (lead, digits, trail string, ok bool) {
	i := len(leadingLetters(chunk))
	j := i
	for j < len(chunk) && (isModelDigit(chunk[j]) || chunk[j] == '.') {
		j++
	}
	k := j + len(leadingLetters(chunk[j:]))
	return chunk[:i], chunk[i:j], chunk[j:k], k == len(chunk)
}

func leadingLetters(s string) string {
	i := 0
	for i < len(s) && isModelLetter(s[i]) {
		i++
	}
	return s[:i]
}

func isSnapshotNumber(digits string) bool {
	if strings.IndexByte(digits, '.') >= 0 {
		return false
	}
	return len(digits) >= 4 || (len(digits) >= 2 && digits[0] == '0')
}

func parseVersionParts(digits string) []int {
	parts := strings.Split(digits, ".")
	if len(parts) > 3 {
		parts = parts[:3]
	}
	version := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n > 999 {
			return nil
		}
		version = append(version, n)
	}
	return version
}

func isModelLetter(c byte) bool { return c >= 'a' && c <= 'z' }

func isModelDigit(c byte) bool { return c >= '0' && c <= '9' }
