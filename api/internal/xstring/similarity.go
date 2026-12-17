package xstring

// JaroWinkler computes the Jaro-Winkler similarity between two strings.
// The score is in [0,1], where 1 means an exact match.
// It is implemented locally to avoid pulling an external dependency for a single use.
func JaroWinkler(a, b string) float64 {
	// Fast paths for empty strings.
	if a == "" && b == "" {
		return 1
	}
	if a == "" || b == "" {
		return 0
	}

	ar := []rune(a)
	br := []rune(b)

	lenA := len(ar)
	lenB := len(br)

	// Maximum distance within which to search for matching characters.
	matchDistance := max(lenA, lenB)/2 - 1
	if matchDistance < 0 {
		matchDistance = 0
	}

	matchesA := make([]bool, lenA)
	matchesB := make([]bool, lenB)

	matches := 0
	transpositions := 0

	// Count matches.
	for i := 0; i < lenA; i++ {
		start := max(0, i-matchDistance)
		end := min(lenB-1, i+matchDistance)

		for j := start; j <= end; j++ {
			if matchesB[j] {
				continue
			}
			if ar[i] != br[j] {
				continue
			}
			matchesA[i] = true
			matchesB[j] = true
			matches++
			break
		}
	}

	if matches == 0 {
		return 0
	}

	// Count transpositions.
	k := 0
	for i := 0; i < lenA; i++ {
		if !matchesA[i] {
			continue
		}
		for !matchesB[k] {
			k++
		}
		if ar[i] != br[k] {
			transpositions++
		}
		k++
	}

	transpositions /= 2

	jaro := (float64(matches)/float64(lenA) + float64(matches)/float64(lenB) + (float64(matches)-float64(transpositions))/float64(matches)) / 3

	// Winkler bonus for common prefix (up to 4 characters).
	prefix := 0
	limit := min(4, min(lenA, lenB))
	for i := 0; i < limit; i++ {
		if ar[i] != br[i] {
			break
		}
		prefix++
	}

	const scaling = 0.1
	jw := jaro + float64(prefix)*scaling*(1-jaro)

	if jw > 1 {
		return 1
	}
	return jw
}

// Similarity is a convenience wrapper kept to mirror the previous API usage.
func Similarity(a, b string) float64 {
	return JaroWinkler(a, b)
}
