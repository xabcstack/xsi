package xstring

import "strings"

// WildcardPatternScore captures how well a wildcard pattern describes a model.
// It is used only after the pattern is known to match the model.
type WildcardPatternScore struct {
	TrailingDistance int
	SuffixLiteralLen int
	PrefixLiteralLen int
	TotalLiteralLen  int
}

// ScoreWildcardPattern ranks a matching wildcard pattern against a concrete
// model name. The score prefers patterns whose last literal fragment lands
// closer to the end of the model, then falls back to anchored suffix/prefix
// strength and overall literal specificity.
func ScoreWildcardPattern(pattern, value string) WildcardPatternScore {
	score := WildcardPatternScore{
		TrailingDistance: len(value) + len(pattern),
	}

	if pattern == "" {
		return score
	}

	searchFrom := 0
	var lastPart string

	for startPart := 0; startPart <= len(pattern); {
		nextStar := strings.IndexByte(pattern[startPart:], '*')
		endPart := len(pattern)
		if nextStar >= 0 {
			endPart = startPart + nextStar
		}

		part := pattern[startPart:endPart]
		if part == "" {
			if nextStar < 0 {
				break
			}
			startPart = endPart + 1
			continue
		}

		idx := strings.Index(value[searchFrom:], part)
		if idx < 0 {
			// Fallback for unexpected callers. Matching should already be checked
			// before scoring, but keeping this path makes ordering deterministic.
			return score
		}

		start := searchFrom + idx
		end := start + len(part)

		if score.PrefixLiteralLen == 0 && start == 0 {
			score.PrefixLiteralLen = len(part)
		}

		score.TotalLiteralLen += len(part)
		score.TrailingDistance = len(value) - end

		lastPart = part
		searchFrom = end

		if nextStar < 0 {
			break
		}
		startPart = endPart + 1
	}

	if lastPart != "" && score.TrailingDistance == 0 {
		score.SuffixLiteralLen = len(lastPart)
	}

	return score
}

// BetterWildcardPattern reports whether candidate should beat current.
func BetterWildcardPattern(candidatePattern string, candidate WildcardPatternScore, currentPattern string, current WildcardPatternScore) bool {
	switch {
	case candidate.TrailingDistance != current.TrailingDistance:
		return candidate.TrailingDistance < current.TrailingDistance
	case candidate.SuffixLiteralLen != current.SuffixLiteralLen:
		return candidate.SuffixLiteralLen > current.SuffixLiteralLen
	case candidate.PrefixLiteralLen != current.PrefixLiteralLen:
		return candidate.PrefixLiteralLen > current.PrefixLiteralLen
	case candidate.TotalLiteralLen != current.TotalLiteralLen:
		return candidate.TotalLiteralLen > current.TotalLiteralLen
	}

	candidateStars := strings.Count(candidatePattern, "*")
	currentStars := strings.Count(currentPattern, "*")
	switch {
	case candidateStars != currentStars:
		return candidateStars < currentStars
	case len(candidatePattern) != len(currentPattern):
		return len(candidatePattern) > len(currentPattern)
	case candidatePattern != currentPattern:
		return candidatePattern < currentPattern
	default:
		return false
	}
}
