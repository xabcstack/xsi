package pkg

import (
	"regexp"
	"strings"
	"sync"

	"xsi/internal/xstring"
)

type ModelMapper struct {
	Mapping            map[string]string
	wildcardRegexCache sync.Map
	modelMapperMutex   sync.RWMutex
}

func NewModelMapper(mapping map[string]string) *ModelMapper {
	if mapping == nil {
		mapping = make(map[string]string)
	}
	return &ModelMapper{
		Mapping: mapping,
	}
}

// GetModel is called by concurrent requests that share one mapper through
// the provider config cache. A wildcard hit writes the exact name back into
// Mapping, so the lookup has to hold the lock as well: an unlocked map read
// beside that write ends the process.
func (m *ModelMapper) GetModel(model string) (string, bool) {
	m.modelMapperMutex.RLock()
	value, ok := m.Mapping[model]
	m.modelMapperMutex.RUnlock()
	if ok {
		return value, true
	}

	m.modelMapperMutex.Lock()
	defer m.modelMapperMutex.Unlock()

	if value, ok := m.findModel(model); ok {
		if len(m.Mapping) > 256 {
			m.resetModelMapper(m.Mapping)
		}
		m.Mapping[model] = value
		return value, true
	}
	return "", false
}

func (m *ModelMapper) findModel(model string) (string, bool) {
	var bestPattern string
	var bestMatch string
	var bestScore xstring.WildcardPatternScore
	var found bool

	for key, value := range m.Mapping {
		if key != "*" && strings.Contains(key, "*") && m.matchWildcard(key, model) {
			score := xstring.ScoreWildcardPattern(key, model)
			if !found || xstring.BetterWildcardPattern(key, score, bestPattern, bestScore) {
				bestPattern = key
				bestMatch = value
				bestScore = score
				found = true
			}
		}
	}

	return bestMatch, found
}

func (m *ModelMapper) matchWildcard(pattern, str string) bool {
	if re, ok := m.wildcardRegexCache.Load(pattern); ok {
		return re.(*regexp.Regexp).MatchString(str)
	}

	var sb strings.Builder
	sb.WriteString("^")
	for _, c := range pattern {
		if c == '*' {
			sb.WriteString(".*")
		} else {
			sb.WriteRune(c)
		}
	}
	sb.WriteString("$")

	re := regexp.MustCompile(sb.String())
	m.wildcardRegexCache.Store(pattern, re)

	return re.MatchString(str)
}

func (m *ModelMapper) resetModelMapper(mapper map[string]string) {
	var keysToDelete []string
	for key, value := range mapper {
		shouldDelete := false

		if strings.Contains(key, "*") {
			for k, v := range mapper {
				if key != k && m.matchWildcard(key, k) && value == v {
					keysToDelete = append(keysToDelete, k)
				}
			}
		} else {
			if strings.ToLower(key) == value {
				shouldDelete = true
			}
		}

		if shouldDelete {
			keysToDelete = append(keysToDelete, key)
		}
	}

	for _, key := range keysToDelete {
		delete(mapper, key)
	}
}
