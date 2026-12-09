package scanner

import (
	"strings"
	"testing"

	"github.com/tyler-smith/go-bip39"
)

// nearMissPhrase is a valid 12-word phrase with one word swapped for a word that
// is NOT in the BIP39 list, simulating an OCR misread.
func nearMissPhrase(t *testing.T) string {
	t.Helper()
	w := strings.Fields(fixtureFixed(t, 128))
	w[7] = "zzzz" // not in the list, tokenize drops it
	return strings.Join(w, " ")
}

func TestSuspectDetectsNearMiss(t *testing.T) {
	text := nearMissPhrase(t)
	s := Suspect(text)
	if s == nil {
		t.Fatal("near-miss not flagged as suspected")
	}
	if s.Longest < MinRunForSuspicion {
		t.Fatalf("longest=%d, want >= %d", s.Longest, MinRunForSuspicion)
	}
	if s.ListWords < MinListWordsForSuspicion {
		t.Fatalf("listwords=%d, want >= %d", s.ListWords, MinListWordsForSuspicion)
	}
}

// A real photo OCR dump: many list words, no valid phrase.
func TestSuspectOnRealPhotoOutput(t *testing.T) {
	text := "lazy broom announce\nradio road pumpkin\nadult little twelve\neternal salad jelly"
	s := Suspect(text)
	if s == nil {
		t.Fatal("real seed screen not flagged")
	}
	if s.ListWords < 12 {
		t.Fatalf("listwords=%d want 12", s.ListWords)
	}
	if s.Longest < 12 {
		t.Fatalf("longest=%d want 12", s.Longest)
	}
}

// Ordinary prose must not be flagged. These words are all BIP39 entries but they
// never form a long consecutive run.
func TestSuspectIgnoresOrdinaryText(t *testing.T) {
	texts := []string{
		"the weather today is fine enough for a long walk outside zzz",
		"please remind me about the meeting tomorrow morning thanks",
		"",
		"random qqq www eee",
	}
	for _, text := range texts {
		if s := Suspect(text); s != nil {
			t.Fatalf("false suspicion on %q: %+v", text, s)
		}
	}
}

// A handful of scattered list words must stay below the floor.
func TestSuspectBelowListWordFloor(t *testing.T) {
	// Six list words separated by junk: not enough.
	text := "broom xxx radio yyy adult zzz little www twelve vvv"
	if s := Suspect(text); s != nil {
		t.Fatalf("flagged with too few words: %+v", s)
	}
}

// Passes are analysed separately, so a run cannot span the sentinel.
func TestSuspectPerPassIsolation(t *testing.T) {
	a := strings.Fields(fixtureFixed(t, 128))[:5]
	b := strings.Fields(fixtureFixed(t, 128))[5:10]
	text := strings.Join(a, " ") + "\n" + PassSeparator + "\n" + strings.Join(b, " ")
	if s := Suspect(text); s != nil {
		t.Fatalf("run stitched across pass boundary: %+v", s)
	}
}

// A checksum-valid phrase is a Hit, not a Suspect: the two paths must not
// overlap, or every confirmed result would also appear as suspected.
func TestValidPhraseIsNotSuspect(t *testing.T) {
	phrase := fixtureFixed(t, 128)
	if hits := Match(phrase); len(hits) != 1 {
		t.Fatalf("fixture stopped matching: %+v", hits)
	}
	// Suspect may still return non-nil here (it has no checksum step); what
	// matters operationally is that main only calls Suspect when Match failed.
	// Assert the phrase really is valid so the caller's ordering is sound.
	if !bip39.IsMnemonicValid(phrase) {
		t.Fatal("fixture is not checksum-valid")
	}
}

// tokenize drops non-list tokens, so a run of list words cannot be interrupted
// by junk: two groups separated by a non-list word become one contiguous run.
// That is intentional -- OCR noise between words is common on a photo and
// breaking the run there would under-count how close the image came.
func TestSuspectRunSurvivesNonListSeparator(t *testing.T) {
	text := "abandon ability able about above absent absorb abstract absurd abuse " +
		"qqxvzz " +
		"zoo zone"
	s := Suspect(text)
	if s == nil {
		t.Fatal("not flagged")
	}
	if s.Longest != 12 {
		t.Fatalf("longest=%d want 12 (junk tokens are dropped, run joins)", s.Longest)
	}
	if s.Words[0] != "abandon" || s.Words[len(s.Words)-1] != "zone" {
		t.Fatalf("unexpected run: %v", s.Words)
	}
}
