package scanner

import "strings"

// Suspicion is a near-miss: OCR found enough BIP39 words that the image almost
// certainly contains a seed phrase, but the sequence did not assemble into a
// checksum-valid phrase.
//
// This exists because a skewed or moiré-heavy photo of a seed screen can lose or
// misread a word, and reporting it as "clean" throws away a real find. Marking
// it 疑似 lets the operator look at the image themselves.
type Suspicion struct {
	// Words is the longest run of consecutive list words found, in order.
	Words []string
	// Longest is len(Words): how close to a full phrase the run got.
	Longest int
	// ListWords is how many distinct BIP39 words the whole image yielded.
	ListWords int
}

// MinListWordsForSuspicion is the floor below which an image is not reported at
// all. Eight is deliberate: a 12-word phrase with a few OCR errors still leaves
// eight recognisable words, while ordinary photos rarely produce that many.
const MinListWordsForSuspicion = 8

// MinRunForSuspicion is the longest consecutive list-word run required. Nine
// means OCR saw a near-complete phrase rather than dictionary words that happen
// to sit next to each other.
const MinRunForSuspicion = 9

// Suspect returns a Suspicion when text looks like a seed phrase that failed to
// validate, and nil when it does not.
//
// Deliberately separate from Match: Match only ever returns checksum-valid
// phrases, and mixing near-misses into it would make every hit untrustworthy.
func Suspect(text string) *Suspicion {
	best := &Suspicion{}
	distinct := make(map[string]struct{})

	for _, pass := range strings.Split(text, PassSeparator) {
		tokens := tokenize(pass)

		longest := 0
		var bestRun []string
		cur := make([]string, 0, 24)

		for _, tok := range tokens {
			if _, ok := wordSet[tok]; ok {
				distinct[tok] = struct{}{}
				cur = append(cur, tok)
				if len(cur) > longest {
					longest = len(cur)
					bestRun = append([]string(nil), cur...)
				}
			} else {
				cur = cur[:0]
			}
		}

		if longest > best.Longest {
			best.Longest = longest
			best.Words = bestRun
		}
	}

	best.ListWords = len(distinct)

	if best.Longest < MinRunForSuspicion || best.ListWords < MinListWordsForSuspicion {
		return nil
	}
	return best
}
