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
	d.Header = "助记词批量命中"

	d.Add(entry("IMG_1.HEIC", 12))
	d.Add(entry("IMG_2.HEIC", 24))

	now := time.Now()
	msg := d.Take(now)
	if msg == "" {
		t.Fatal("empty message")
	}
	for _, want := range []string{"助记词批量命中", "确认: 2", "疑似: 0", "确认命中", "IMG_1.HEIC", "IMG_2.HEIC", "12词", "24词"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in:\n%s", want, msg)
		}
	}
	if d.Len() != 0 {
		t.Fatalf("not drained: %d", d.Len())
	}
	// Second take on an empty digest yields nothing.
	if again := d.Take(now); again != "" {
		t.Fatalf("empty digest produced %q", again)
	}
}

// Suspected and confirmed entries must render in separate sections: a suspected
// image has not passed the checksum, and mixing it into the confirmed list
// would make every entry untrustworthy.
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

	confIdx := strings.Index(msg, "【确认命中】")
	susIdx := strings.Index(msg, "【疑似命中】")
	if confIdx < 0 || susIdx < 0 {
		t.Fatalf("sections missing:\n%s", msg)
	}
	if confIdx > susIdx {
		t.Fatal("suspected section rendered before confirmed")
	}
	if !strings.Contains(msg, "确认: 1") || !strings.Contains(msg, "疑似: 1") {
		t.Fatalf("counts wrong:\n%s", msg)
	}

	// The confirmed file must not appear under the suspected heading.
	goodPos := strings.Index(msg, "GOOD.HEIC")
	if goodPos > susIdx {
		t.Fatal("confirmed entry listed under the suspected section")
	}
	if !strings.Contains(msg, "最长连续 11 词") {
		t.Fatalf("suspected detail missing:\n%s", msg)
	}
}

// A suspected entry must never print a phrase as if it were confirmed.
func TestDigestSuspectedHasNoPhraseLine(t *testing.T) {
	d := NewDigest()
	b := entry("MAYBE.HEIC", 0)
	b.Longest = 10
	b.ListWords = 12
	b.Words = []string{"abandon", "ability"}
	d.AddSuspicious(b)

	msg := d.Take(time.Now())
	if strings.Contains(msg, "10词:") || strings.Contains(msg, "0词:") {
		t.Fatalf("suspected entry printed like a confirmed phrase:\n%s", msg)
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

func TestDigestMaxEntries(t *testing.T) {
	d := NewDigest()
	d.FlushAt = 100
	d.MaxEntries = 3

	for i := 0; i < 10; i++ {
		d.Add(entry("f"+string(rune('a'+i)), 12))
	}
	msg := d.Take(time.Now())

	if !strings.Contains(msg, "还有 7 条未列出") {
		t.Fatalf("omitted count missing:\n%s", msg)
	}
	// The first entries must be present, the tail must not.
	if !strings.Contains(msg, "fa") {
		t.Fatal("first entry missing")
	}
	if strings.Contains(msg, "1. fj") {
		t.Fatal("listed past MaxEntries")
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
		t.Fatalf("sent %d lines from an empty digest", n)
	}
}
