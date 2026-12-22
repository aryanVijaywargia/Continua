package coding

import (
	"regexp"
	"slices"
	"strings"
)

var (
	wordOfText = regexp.MustCompile(`[\p{L}\p{N}]+(?:[-_'][\p{L}\p{N}]+)*`)
	// smallWords say nothing about what a request asks for.
	smallWords = map[string]bool{}
)

func init() {
	for word := range strings.FieldsSeq(`a about again all also am an and any are as at be been but by can could did do does for from get go had has have
		how i if in into is it its just let lets make me my no not now of on ok okay one or our out please pls so some sure than thanks that the their them then
		there these they this those to too u up us use want was we well were what when where which who will with would yes you your`) {
		smallWords[word] = true
	}
}

const (
	// Two requests are similar when they share so many telling words, and at least one in
	// similarShare of all that they have.
	similarWords = 3
	similarShare = 2
)

// tellingWords returns the words of a request that say what it asks for, each one time.
func tellingWords(text string) []string {
	var words []string
	for _, word := range wordOfText.FindAllString(strings.ToLower(text), -1) {
		if !smallWords[word] && strings.Trim(word, "0123456789") != "" && !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	slices.Sort(words)
	return words
}

// similar returns the groups of requests that ask for about the same thing in other words. A
// request goes to the group whose first one it shares the most with, so no group can drift away.
func similar(requests []*run) [][]*run {
	type cluster struct {
		place int
		words []string
		runs  []*run
	}
	var clusters []*cluster
	having := map[string][]*cluster{}
	for _, r := range requests {
		words := tellingWords(r.text)
		if len(words) < similarWords {
			continue
		}
		shared := map[*cluster]int{}
		for _, word := range words {
			for _, c := range having[word] {
				shared[c]++
			}
		}
		var best *cluster
		var most float64
		for c, n := range shared {
			together := len(words) + len(c.words) - n
			if part := float64(n) / float64(together); n >= similarWords && n*similarShare >= together && (part > most || part == most && c.place < best.place) {
				best, most = c, part
			}
		}
		if best == nil {
			best = &cluster{place: len(clusters), words: words}
			clusters = append(clusters, best)
			for _, word := range words {
				having[word] = append(having[word], best)
			}
		}
		best.runs = append(best.runs, r)
	}
	groups := make([][]*run, len(clusters))
	for i, c := range clusters {
		groups[i] = c.runs
	}
	return groups
}
