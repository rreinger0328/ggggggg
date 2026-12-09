package notifier

import (
	"strings"
	"testing"
	"time"
)

func entry(name string, count int) Entry {
	w := make([]string, count)
	for i := range w {
		w[i] = "word" + name
	}
	return Entry{File: name, Path: "/pics/" + name, Words: w, Count: count}
}

func TestDigestAddAndFlushAt(t *testing.T) {
	d := NewDigest()
	d.FlushAt = 3

	if d.Add(entry("a", 12)) {
		t.Fatal("flushed too early")
	}
	if d.Add(entry("b", 12)) {
		t.Fatal("flushed too early")
	}
	if !d.Add(entry("c", 12)) {
		t.Fatal("did not signal full at FlushAt")
	}
	if d.Len() != 3 {
		t.Fatalf("len=%d want 3", d.Len())
	}
}

func TestDigestTakeRendersAndDrains(t *testing.T) {
	d := NewDigest()
	d.FlushAt = 100

	d.Add(entry("IMG_1.HEIC", 12))
	d.Add(entry("IMG_2.HEIC", 24))

	now := time.Now()
	msg := d.Take(now)
	if msg == "" {
		t.Fatal("empty message")
	}
	for _, want := range []string{"确认命中", "2 张", "IMG_1.HEIC", "IMG_2.HEIC", "12 词", "24 词"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in:\n%s", want, msg)
		}
	}
	if d.Len() != 0 {
		t.Fatalf("not drained: %d", d.Len())
	}
	if again := d.Take(now); again != "" {
		t.Fatalf("empty digest produced %q", again)
	}
}

// Suspected and confirmed entries render in separate, labelled sections.
func TestDigestSeparatesSuspected(t *testing.T) {
	d := NewDigest()
	d.FlushAt = 100

	d.Add(entry("GOOD.HEIC", 12))
	b := entry("MAYBE.HEIC", 0)
	b.Longest = 11
	b.ListWords = 11
	b.Words = []string{"abandon", "ability"}
	d.AddSuspicious(b)

	msg := d.Take(time.Now())

	confIdx := strings.Index(msg, "确认命中")
	susIdx := strings.Index(msg, "疑似命中")
	if confIdx < 0 || susIdx < 0 {
		t.Fatalf("sections missing:\n%s", msg)
	}
	if confIdx > susIdx {
		t.Fatal("suspected section rendered before confirmed")
	}
	if !strings.Contains(msg, "1 张") {
		t.Fatalf("counts missing:\n%s", msg)
	}
	if goodPos := strings.Index(msg, "GOOD.HEIC"); goodPos > susIdx {
		t.Fatal("confirmed entry listed under the suspected section")
	}
}

// The suspected wording must say what is wrong, not leak internals.
func TestDigestSuspectedWording(t *testing.T) {
	d := NewDigest()
	b := entry("MAYBE.HEIC", 0)
	b.Longest = 10
	b.ListWords = 14
	b.Words = []string{"abandon", "ability", "able"}
	d.AddSuspicious(b)

	msg := d.Take(time.Now())

	if !strings.Contains(msg, "识别到 14 词") {
		t.Fatalf("missing list-word count:\n%s", msg)
	}
	if !strings.Contains(msg, "缺 2 词") {
		t.Fatalf("missing gap count:\n%s", msg)
	}
	if strings.Contains(msg, "最长连续") {
		t.Fatalf("internal wording leaked:\n%s", msg)
	}
}

// Twelve in a row but no checksum match means a word was misread, not missing.
func TestDigestSuspectedMisread(t *testing.T) {
	d := NewDigest()
	b := entry("MAYBE.HEIC", 0)
	b.Longest = 12
	b.ListWords = 12
	d.AddSuspicious(b)

	msg := d.Take(time.Now())
	if !strings.Contains(msg, "有词被认错") {
		t.Fatalf("misread case not distinguished:\n%s", msg)
	}
}

// A suspected entry must never print a phrase line like a confirmed one.
func TestDigestSuspectedHasNoPhraseCount(t *testing.T) {
	d := NewDigest()
	b := entry("MAYBE.HEIC", 0)
	b.Longest = 10
	b.ListWords = 12
	b.Words = []string{"abandon", "ability"}
	d.AddSuspicious(b)

	msg := d.Take(time.Now())
	if strings.Contains(msg, "0 词</code>") {
		t.Fatalf("suspected entry counted like a confirmed phrase:\n%s", msg)
	}
}

func TestDigestTotalCountsBothKinds(t *testing.T) {
	d := NewDigest()
	d.FlushAt = 3
	d.Add(entry("a", 12))
	d.AddSuspicious(entry("b", 0))
	if d.Total() != 2 {
		t.Fatalf("total=%d want 2", d.Total())
	}
	if !d.AddSuspicious(entry("c", 0)) {
		t.Fatal("did not flush at FlushAt across both kinds")
	}
}

// A filename containing HTML metacharacters must not break the message. An
// unescaped '<' makes Telegram reject the whole batch with 400.
func TestDigestEscapesFilenames(t *testing.T) {
	d := NewDigest()
	d.Add(Entry{File: `evil<script>&.HEIC`, Count: 12, Words: []string{"abandon"}})
	d.AddSuspicious(Entry{File: `a&b<c>.png`, Longest: 10, ListWords: 12})

	msg := d.Take(time.Now())
	if strings.Contains(msg, "<script>") {
		t.Fatalf("raw HTML leaked into the message:\n%s", msg)
	}
	if !strings.Contains(msg, "&lt;script&gt;") {
		t.Fatalf("filename not escaped:\n%s", msg)
	}
	if !strings.Contains(msg, "a&amp;b&lt;c&gt;") {
		t.Fatalf("suspected filename not escaped:\n%s", msg)
	}
}

// Long phrases wrap so a 24-word one does not become an unreadable line.
func TestDigestWrapsLongPhrase(t *testing.T) {
	d := NewDigest()
	d.WordsPerLine = 3
	d.Add(entry("BIG.HEIC", 12))

	msg := d.Take(time.Now())
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	last := lines[len(lines)-1]
	// Three words per line means the final phrase row holds at most 3 tokens.
	if n := len(strings.Fields(last)); n > 3 {
		t.Fatalf("phrase not wrapped, last line has %d words: %q", n, last)
	}
}

func TestDigestMaxEntries(t *testing.T) {
	d := NewDigest()
	d.FlushAt = 100
	d.MaxEntries = 3

	for i := 0; i < 10; i++ {
		d.Add(entry("f"+string(rune('a'+i)), 12))
	}
	msg := d.Take(time.Now())

	if !strings.Contains(msg, "另有 7 张未列出") {
		t.Fatalf("omitted count missing:\n%s", msg)
	}
	if !strings.Contains(msg, "fa") {
		t.Fatal("first entry missing")
	}
}

func TestDigestDue(t *testing.T) {
	d := NewDigest()
	d.FlushAt = 100
	d.Interval = 10 * time.Minute

	now := time.Now()
	if d.Due(now) {
		t.Fatal("empty digest is never due")
	}
	d.Add(Entry{File: "x", At: now.Add(-11 * time.Minute)})
	if !d.Due(now) {
		t.Fatal("old entry should be due")
	}
}

func TestDigestSendNoopWhenEmpty(t *testing.T) {
	d := NewDigest()
	n, err := d.Send(nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("sent %d from an empty digest", n)
	}
}
