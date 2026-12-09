package scanner

import (
	"sort"
	"strings"

	"github.com/tyler-smith/go-bip39/wordlists"
)

// validLen are the word counts BIP39 accepts for a 128-256 bit entropy.
var validLen = []int{12, 15, 18, 21, 24}

// wordSet is the official BIP39 English list, used as a fast filter before the
// checksum test. OCR noise produces plausible-looking runs; the checksum kills
// almost all of them.
var wordSet = func() map[string]struct{} {
	m := make(map[string]struct{}, 2048)
	for _, w := range wordlists.English {
		m[w] = struct{}{}
	}
	return m
}()

// Hit is one verified mnemonic found inside an image.
type Hit struct {
	Words []string
	Count int
	// Line is the raw text line the run was extracted from, for debugging.
	Line string
}

// Match extracts candidate word runs from OCR text and keeps only those that
// pass the BIP39 checksum.
//
// Two structural rules keep the output honest:
//   - pass separation: OCR passes are matched independently, so no window
//     straddles the join between two passes.
//   - longest-first: a candidate inside an already-accepted longer phrase is
//     dropped. A 24-word phrase contains 21-word windows that can pass the
//     checksum by coincidence; reporting a fragment of the real phrase as a
//     second find would be a false positive every time.
//
// The same phrase found in two different passes is one find, not two.
func Match(text string) []Hit {
	var hits []Hit
	seen := make(map[string]struct{})

	for _, pass := range strings.Split(text, PassSeparator) {
		for _, h := range matchPass(pass) {
			if _, dup := seen[h.Line]; dup {
				continue
			}
			seen[h.Line] = struct{}{}
			hits = append(hits, h)
		}
	}
	return hits
}

// matchPass runs the sliding window over a single OCR pass.
func matchPass(text string) []Hit {
	tokens := tokenize(text)
	if len(tokens) == 0 {
		return nil
	}

	type candidate struct {
		start int
		n     int
	}
	var cands []candidate

	for _, n := range validLen {
		if len(tokens) < n {
			continue
		}
		for i := 0; i+n <= len(tokens); i++ {
			window := tokens[i : i+n]
			ok := true
			for _, w := range window {
				if _, known := wordSet[w]; !known {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			if !checksumOK(strings.Join(window, " ")) {
				continue
			}
			cands = append(cands, candidate{start: i, n: n})
		}
	}
	if len(cands) == 0 {
		return nil
	}

	// Longest first, then leftmost: the outer phrase always wins.
	sort.SliceStable(cands, func(a, b int) bool {
		if cands[a].n != cands[b].n {
			return cands[a].n > cands[b].n
		}
		return cands[a].start < cands[b].start
	})

	// drop returns true when c sits inside an already-accepted phrase.
	var accepted []candidate
	drop := func(c candidate) bool {
		for _, a := range accepted {
			if c.start >= a.start && c.start+c.n <= a.start+a.n {
				return true
			}
		}
		return false
	}

	for _, c := range cands {
		if drop(c) {
			continue
		}
		accepted = append(accepted, c)
	}

	sort.Slice(accepted, func(a, b int) bool { return accepted[a].start < accepted[b].start })

	hits := make([]Hit, 0, len(accepted))
	for _, a := range accepted {
		window := tokens[a.start : a.start+a.n]
		hits = append(hits, Hit{
			Words: append([]string(nil), window...),
			Count: a.n,
			Line:  strings.Join(window, " "),
		})
	}
	return hits
}

// tokenize lowercases, maps every non a-z character to a space, and keeps only
// tokens that exist in the BIP39 English word list.
//
// The list filter is what makes real OCR output work. A photo of a seed screen
// routinely produces stray letters from UI chrome -- "adult )6 group e)" yields
// a bare "e" -- and a single extra token in the middle shifts every subsequent
// sliding window by one, so a correct 12-word phrase fails its checksum. Since
// the shortest BIP39 word is three letters and every real word is in the list,
// dropping non-list tokens removes the noise without risking a true hit.
//
// Digits are delimiters for the same reason: an index number glued to a word
// must not join it.
func tokenize(text string) []string {
	var sb strings.Builder
	sb.Grow(len(text))
	for _, r := range strings.ToLower(text) {
		switch {
		case r >= 'a' && r <= 'z':
			sb.WriteRune(r)
		default:
			sb.WriteByte(' ')
		}
	}

	fields := strings.Fields(sb.String())
	out := fields[:0]
	for _, f := range fields {
		if _, ok := wordSet[f]; ok {
			out = append(out, f)
		}
	}
	return out
}

// countWordlistWords returns how many distinct tokens in text are BIP39 entries.
//
// The OCR prefilter uses this to decide whether an image is worth the expensive
// crop tier. It is intentionally not a match test: a seed screen yields ten or
// more list words even when the phrase itself cannot be assembled, while a
// normal photo yields a few at most.
func countWordlistWords(text string) int {
	seen := make(map[string]struct{})
	for _, tok := range tokenize(text) {
		seen[tok] = struct{}{}
	}
	return len(seen)
}

// checksumOK runs the real BIP39 validation. Kept behind a small wrapper so the
// dependency is swappable in tests.
func checksumOK(phrase string) bool {
	return bip39IsValid(phrase)
}
