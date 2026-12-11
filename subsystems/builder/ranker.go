package builder

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

func rankOptions(options []choice, filter string) []choice {
	query := strings.ToLower(strings.TrimSpace(filter))
	type match struct {
		option choice
		score  int
	}
	var matches []match
	for _, option := range options {
		if score := matchScore(strings.ToLower(option.Label), query); score != 0 {
			matches = append(matches, match{option: option, score: score})
		}
	}
	slices.SortStableFunc(matches, func(left, right match) int {
		if left.option.Recommended != right.option.Recommended {
			if left.option.Recommended {
				return -1
			}
			return 1
		}
		return cmp.Compare(right.score, left.score)
	})

	ranked := make([]choice, 0, len(matches))
	for _, match := range matches {
		ranked = append(ranked, match.option)
	}
	return ranked
}

func matchScore(label, query string) int {
	switch {
	case query == "":
		return 1
	case label == query:
		return 5
	case strings.HasPrefix(label, query):
		return 4
	}
	if strings.Contains(label, query) {
		atBoundary := true
		for i, r := range label {
			if atBoundary && strings.HasPrefix(label[i:], query) {
				return 3
			}
			atBoundary = !unicode.IsLetter(r) && !unicode.IsNumber(r)
		}
		return 2
	}

	rest := label
	for _, r := range query {
		_, suffix, found := strings.Cut(rest, string(r))
		if !found {
			return 0
		}
		rest = suffix
	}
	return 1
}
