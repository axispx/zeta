// Package search provides fuzzy filtering behind the @ file mentions and model/provider pickers.
package search

import "github.com/sahilm/fuzzy"

// Indices returns indexes into haystacks matching query, best match first.
// An empty query returns every index in order.
// Matching is fuzzy (subsequence), suited to file paths and free-form names.
func Indices(query string, haystacks []string) []int {
	return indicesN(query, haystacks, 0)
}

func indicesN(query string, haystacks []string, limit int) []int {
	if len(haystacks) == 0 {
		return nil
	}
	if query == "" {
		n := len(haystacks)
		if limit > 0 && n > limit {
			n = limit
		}
		idx := make([]int, n)
		for i := range idx {
			idx[i] = i
		}
		return idx
	}
	results := fuzzy.Find(query, haystacks)
	n := len(results)
	if limit > 0 && n > limit {
		n = limit
	}
	idx := make([]int, n)
	for i := 0; i < n; i++ {
		idx[i] = results[i].Index
	}
	return idx
}

// Filter returns items whose haystack matches query, best match first (fuzzy).
func Filter[T any](query string, items []T, haystack func(T) string) []T {
	return FilterN(query, items, 0, haystack)
}

// FilterN is Filter capped at limit results (best first). limit <= 0 means no cap.
// Prefer this for UI lists that only render a few rows (e.g. @ file picker).
func FilterN[T any](query string, items []T, limit int, haystack func(T) string) []T {
	if len(items) == 0 {
		return nil
	}
	// Empty query + cap: avoid building haystacks for the whole inventory.
	if query == "" && limit > 0 {
		n := limit
		if n > len(items) {
			n = len(items)
		}
		out := make([]T, n)
		copy(out, items[:n])
		return out
	}
	stacks := make([]string, len(items))
	for i, item := range items {
		stacks[i] = haystack(item)
	}
	idx := indicesN(query, stacks, limit)
	out := make([]T, len(idx))
	for i, j := range idx {
		out[i] = items[j]
	}
	return out
}
