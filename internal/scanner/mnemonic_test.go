package scanner

import (
	"strings"
	"testing"

	"github.com/tyler-smith/go-bip39"
)

// fixture produces a real valid mnemonic so the test never hard-codes a phrase
// that could drift from the BIP39 list.
func fixture(t *testing.T, bits int) string {
	t.Helper()
	entropy, err := bip39.NewEntropy(bits)
	if err != nil {
		t.Fatalf("entropy: %v", err)
	}
	m, err := bip39.NewMnemonic(entropy)
	if err != nil {
		t.Fatalf("mnemonic: %v", err)
	}
	return m
}

func TestMatchExactLine(t *testing.T) {
	phrase := fixture(t, 128) // 12 words
	hits := Match(phrase)
	if len(hits) != 1 {
		t.Fatalf("want 1 hit, got %d", len(hits))
	}
	if hits[0].Count != 12 {
		t.Fatalf("want 12 words, got %d", hits[0].Count)
	}
	if strings.Join(hits[0].Words, " ") != phrase {
		t.Fatalf("words mismatch:\n got %q\nwant %q", strings.Join(hits[0].Words, " "), phrase)
	}
}

func TestMatchAllWordCounts(t *testing.T) {
	for _, bits := range []int{128, 160, 192, 224, 256} {
		phrase := fixture(t, bits)
		hits := Match(phrase)
		if len(hits) != 1 {
			t.Fatalf("bits=%d: want 1 hit, got %d", bits, len(hits))
		}
		if hits[0].Count != len(strings.Fields(phrase)) {
			t.Fatalf("bits=%d: count %d", bits, hits[0].Count)
		}
	}
}

// The realistic case: OCR output surrounding the phrase, numbered prefix,
// punctuation and mixed case.
//
// The surrounding words are deliberately NOT BIP39 entries. Ordinary English
// contains list words (e.g. "this"), and such a word adjacent to the phrase can
// form a second checksum-valid 12-word window by chance -- correct behaviour,
// but it makes the assertion depend on the random fixture.
func TestMatchEmbeddedInNoise(t *testing.T) {
	phrase := fixture(t, 128)
	ocr := "Walletbackupnotes qxzv\n1. " + strings.ToUpper(phrase) + "\n\nzzz www qqq\n"
	hits := Match(ocr)
	if len(hits) != 1 {
		t.Fatalf("want 1 hit, got %d: %+v", len(hits), hits)
	}
	if hits[0].Line != phrase {
		t.Fatalf("got %q want %q", hits[0].Line, phrase)
	}
}

// A wrong checksum must never be reported: this is the whole point of the
// BIP39 validation step.
func TestRejectsBadChecksum(t *testing.T) {
	words := strings.Fields(fixture(t, 128))
	original := strings.Join(words, " ")

	// Search for a replacement that is a real word but breaks the checksum.
	// Some substitutions happen to stay valid, so scan until one does not.
	replaced := false
	for _, alt := range wordlistSample() {
		if alt == words[len(words)-1] {
			continue
		}
		trial := append([]string(nil), words...)
		trial[len(trial)-1] = alt
		if bip39.IsMnemonicValid(strings.Join(trial, " ")) {
			continue
		}
		hits := Match(strings.Join(trial, " "))
		if len(hits) != 0 {
			t.Fatalf("bad checksum accepted: %+v", hits)
		}
		replaced = true
		break
	}
	if !replaced {
		t.Fatal("could not construct an invalid phrase")
	}

	// And the control: the untouched phrase still matches.
	if hits := Match(original); len(hits) != 1 {
		t.Fatalf("control phrase stopped matching: %+v", hits)
	}
}

func wordlistSample() []string {
	return []string{"abandon", "ability", "able", "about", "above", "absent"}
}

// fixtureFixed is a mnemonic derived from a fixed entropy value, so tests that
// need a stable phrase get one without depending on the random fixture.
func fixtureFixed(t *testing.T, bits int) string {
	t.Helper()
	entropy := make([]byte, bits/8)
	for i := range entropy {
		entropy[i] = byte(i * 7)
	}
	m, err := bip39.NewMnemonic(entropy)
	if err != nil {
		t.Fatalf("mnemonic: %v", err)
	}
	return m
}

func TestRejectsUnknownWords(t *testing.T) {
	words := strings.Fields(fixture(t, 128))
	words[3] = "notaword"
	if hits := Match(strings.Join(words, " ")); len(hits) != 0 {
		t.Fatalf("unknown word accepted: %+v", hits)
	}
}

// Three OCR passes returning the same phrase must collapse to one hit.
func TestDeduplicatesAcrossPasses(t *testing.T) {
	phrase := fixture(t, 128)
	text := phrase + "\n" + PassSeparator + "\n" + phrase + "\n" + PassSeparator + "\n" + phrase
	hits := Match(text)
	if len(hits) != 1 {
		for _, h := range hits {
			t.Logf("hit: %s", h.Line)
		}
		t.Fatalf("want 1 deduped hit, got %d", len(hits))
	}
	if hits[0].Line != phrase {
		t.Fatalf("got %q want %q", hits[0].Line, phrase)
	}
}

// A phrase that ends one pass and starts the next must not produce a phantom
// window straddling the join.
func TestNoWindowStraddlesPassBoundary(t *testing.T) {
	phrase := fixture(t, 128)
	words := strings.Fields(phrase)
	// Split the phrase across the boundary: neither half contains a whole
	// valid phrase, and the join must not be stitched back together.
	head := strings.Join(words[:8], " ")
	tail := strings.Join(words[8:], " ")
	text := head + "\n" + PassSeparator + "\n" + tail
	if hits := Match(text); len(hits) != 0 {
		t.Fatalf("window straddled the pass boundary: %+v", hits)
	}
}

// A run longer than any valid mnemonic length that happens to contain a valid
// window must report the window, not the whole run. This is the panorama case:
// OCR merges several phrases into one line.
func TestLongRunContainingPhrase(t *testing.T) {
	// Deterministic phrases with real checksums, so the fixture never guesses
	// at the word list. The all-abandon phrase is the BIP39 reference vector
	// for 128 bits of zero entropy.
	a := "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	b := fixtureFixed(t, 128)

	if !bip39.IsMnemonicValid(a) || !bip39.IsMnemonicValid(b) {
		t.Fatal("fixture phrases are not valid mnemonics")
	}

	hits := Match(a + " " + b)
	found := false
	for _, h := range hits {
		if h.Line == b || strings.Contains(h.Line, b) {
			found = true
		}
	}
	if !found {
		t.Fatalf("second phrase in a merged run was missed: %+v", hits)
	}
}

// Longest-first: when a valid longer phrase also yields valid fragments, only
// the outer phrase is reported.
func TestLongestPhraseWins(t *testing.T) {
	phrase := fixture(t, 256) // 24 words
	hits := Match(phrase)
	if len(hits) != 1 {
		t.Fatalf("want 1 hit, got %d", len(hits))
	}
	if hits[0].Count != 24 {
		t.Fatalf("want the 24-word phrase, got %d words: %s", hits[0].Count, hits[0].Line)
	}
}

func TestEmptyAndGarbage(t *testing.T) {
	for _, s := range []string{"", "   \n\t", "hello world this is prose not a wallet"} {
		if hits := Match(s); len(hits) != 0 {
			t.Fatalf("false positive on %q: %+v", s, hits)
		}
	}
}

func TestTokenizeStripsNoise(t *testing.T) {
	got := tokenize("Abandon, ABILITY; able_about! 12 above")
	want := []string{"abandon", "ability", "able", "about", "above"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v want %v", got, want)
	}
}

// Non-list tokens are dropped, not just non-letters. These came from a real
// photo of a seed phrase screen: UI chrome around the words produced this
// garbage, and the bare "e" between group and ski broke an otherwise valid
// 12-word phrase.
func TestTokenizeDropsNonWordlistTokens(t *testing.T) {
	raw := "18:08 GEE -. SM bicia ARMEMS MRR, HMR entail " +
		"acoustic absent adult )6 group e) ski conduct relax bacon"
	got := tokenize(raw)
	want := "acoustic absent adult group ski conduct relax bacon"
	if strings.Join(got, " ") != want {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

// Regression for the real case: a photographed seed screen where OCR inserted a
// stray "e" mid-sequence. Before the wordlist filter this produced zero hits.
func TestRealOCRPhotoRegression(t *testing.T) {
	// Verbatim tesseract output from a phone photo of a 12-word backup screen.
	raw := "18:08 GEE -. \\\\\n" +
		"|\n" +
		"SM bicia\n" +
		"ARMEMS MRR, HMR entail\n" +
		"\n" +
		"| acoustic absent 4\n" +
		"3 raise 4 public\n" +
		"\n" +
		"adult )6 group e)\n" +
		"\n" +
		"ski 08 conduct\n" +
		"\n" +
		"relax bacon\n" +
		"| debris 12. unveil\n" +
		"\n" +
		"@ wamaica\n" +
		"EE\n"

	hits := Match(raw)
	if len(hits) != 1 {
		t.Fatalf("want 1 hit from the real OCR capture, got %d: %+v", len(hits), hits)
	}
	if hits[0].Count != 12 {
		t.Fatalf("want 12 words, got %d", hits[0].Count)
	}
	want := "acoustic absent raise public adult group ski conduct relax bacon debris unveil"
	if hits[0].Line != want {
		t.Fatalf("got  %q\nwant %q", hits[0].Line, want)
	}
	if !bip39.IsMnemonicValid(hits[0].Line) {
		t.Fatal("matched phrase is not checksum-valid")
	}
}
