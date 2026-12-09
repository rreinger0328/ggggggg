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
	for _, want := range []string{"助记词批量命中", "数量: 2", "IMG_1.HEIC", "IMG_2.HEIC", "12词", "24词"} {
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
