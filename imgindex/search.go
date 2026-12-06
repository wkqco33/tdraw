package imgindex

import (
	"cmp"
	"container/heap"
	"slices"
	"strings"
)

// Search returns entries ranked by simple local token matching.
func (idx *Index) Search(query string, limit int) []Entry {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return []Entry{}
	}
	bounded := limit > 0 && limit < len(idx.Entries)
	capacity := len(idx.Entries)
	if bounded {
		capacity = limit
	}
	results := make(searchResults, 0, capacity)
	for position, entry := range idx.Entries {
		path, description := strings.ToLower(entry.Path), strings.ToLower(entry.Description)
		score := 0
		for _, term := range terms {
			if strings.Contains(path, term) || strings.Contains(description, term) {
				score++
			}
		}
		if score == 0 {
			continue
		}
		match := searchResult{position: position, path: entry.Path, score: score}
		if !bounded || len(results) < limit {
			results = append(results, match)
			if bounded && len(results) == limit {
				heap.Init(&results)
			}
		} else if compareMatches(match, results[0]) < 0 {
			results[0] = match
			heap.Fix(&results, 0)
		}
	}

	slices.SortFunc(results, compareMatches)
	out := make([]Entry, len(results))
	for i, result := range results {
		out[i] = idx.Entries[result.position]
	}
	return out
}

type searchResult struct {
	position int
	path     string
	score    int
}

func compareMatches(a, b searchResult) int {
	if order := cmp.Compare(b.score, a.score); order != 0 {
		return order
	}
	if order := cmp.Compare(a.path, b.path); order != 0 {
		return order
	}
	return cmp.Compare(a.position, b.position)
}

// searchResults keeps the lowest-ranked retained match at the heap root.
type searchResults []searchResult

func (r searchResults) Len() int           { return len(r) }
func (r searchResults) Less(i, j int) bool { return compareMatches(r[i], r[j]) > 0 }
func (r searchResults) Swap(i, j int)      { r[i], r[j] = r[j], r[i] }
func (r *searchResults) Push(x any)        { *r = append(*r, x.(searchResult)) }
func (r *searchResults) Pop() any {
	last := len(*r) - 1
	value := (*r)[last]
	*r = (*r)[:last]
	return value
}
