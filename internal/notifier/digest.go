package notifier

import (
	"context"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"
)

// Digest batches hits and sends one summary message instead of one message per
// hit.
//
// At two to ten percent hit rate on ten thousand images a day that is two
// hundred to a thousand separate Telegram messages a day, which buries the
// chat. A digest keeps the operator's phone readable and lets each message
// carry a whole batch's worth of context.
//
// Confirmed hits and suspected ones are rendered in separate, visually distinct
// sections: a suspected image has not passed the checksum, and mixing it into
// the confirmed list would make every entry untrustworthy.
type Digest struct {
	// FlushAt sends as soon as this many entries are queued (either kind).
	FlushAt int
	// Interval sends whatever is queued after this long, even if below FlushAt.
	Interval time.Duration
	// MaxEntries caps how many hits one section lists.
	MaxEntries int
	// WordsPerLine wraps a phrase for readability.
	WordsPerLine int

	mu       sync.Mutex
	entries  []Entry
	suspects []Entry
	lastAt   time.Time
}

// Entry is one hit inside a digest.
type Entry struct {
	File  string
	Path  string
	Words []string
	Count int
	// Longest is set for suspected entries: the longest run of list words seen.
	Longest int
	// ListWords is set for suspected entries: distinct BIP39 words found.
	ListWords int
	// At is when the hit was recorded.
	At time.Time
}

func NewDigest() *Digest {
	return &Digest{
		FlushAt:      20,
		Interval:     10 * time.Minute,
		MaxEntries:   50,
		WordsPerLine: 3,
	}
}

// Add queues a confirmed entry and reports whether the buffer is now full.
func (d *Digest) Add(e Entry) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.At.IsZero() {
		e.At = time.Now()
	}
	d.entries = append(d.entries, e)
	return d.total() >= d.FlushAt
}

// AddSuspicious queues a near-miss. Returns whether the buffer is now full.
func (d *Digest) AddSuspicious(e Entry) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.At.IsZero() {
		e.At = time.Now()
	}
	d.suspects = append(d.suspects, e)
	return d.total() >= d.FlushAt
}

// total must be called with the lock held.
func (d *Digest) total() int {
	return len(d.entries) + len(d.suspects)
}

// Len reports the queue depth of confirmed entries.
func (d *Digest) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.entries)
}

// Suspects reports the queue depth of suspected entries.
func (d *Digest) Suspects() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.suspects)
}

// Total reports the combined queue depth.
func (d *Digest) Total() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.total()
}

// Due reports whether the flush interval has elapsed and there is something to
// send.
func (d *Digest) Due(now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.total() == 0 {
		return false
	}
	first := d.oldestLocked()
	if d.lastAt.IsZero() {
		return now.Sub(first) >= d.Interval
	}
	return now.Sub(d.lastAt) >= d.Interval
}

func (d *Digest) oldestLocked() time.Time {
	var oldest time.Time
	for _, e := range d.entries {
		if oldest.IsZero() || e.At.Before(oldest) {
			oldest = e.At
		}
	}
	for _, e := range d.suspects {
		if oldest.IsZero() || e.At.Before(oldest) {
			oldest = e.At
		}
	}
	return oldest
}

// Take drains the queue and renders one HTML message. Returns empty string when
// there is nothing to send.
//
// HTML mode gives the two tiers real visual separation; every value that comes
// from a filename is escaped, because a name with '<' would otherwise break the
// whole message and produce a 400 from Telegram.
func (d *Digest) Take(now time.Time) string {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.total() == 0 {
		return ""
	}
	confirmed := d.entries
	suspects := d.suspects
	d.entries = nil
	d.suspects = nil
	d.lastAt = now

	var sb strings.Builder

	if len(confirmed) > 0 {
		fmt.Fprintf(&sb, "<b>🔴 确认命中 · %d 张</b>\n", len(confirmed))
		sb.WriteString("<code>━━━━━━━━━━━━━━━━━━</code>\n")
		writeConfirmed(&sb, confirmed, d.MaxEntries, d.WordsPerLine)
	}

	if len(suspects) > 0 {
		if len(confirmed) > 0 {
			sb.WriteString("\n")
		}
		fmt.Fprintf(&sb, "<b>🟡 疑似命中 · %d 张</b>\n", len(suspects))
		sb.WriteString("<code>━━━━━━━━━━━━━━━━━━</code>\n")
		writeSuspected(&sb, suspects, d.MaxEntries)
		sb.WriteString("\n<i>疑似项未通过校验，请看原图确认</i>\n")
	}

	return sb.String()
}

// writeConfirmed renders the checksum-passed section.
func writeConfirmed(sb *strings.Builder, list []Entry, max, perLine int) {
	shown, omitted := cut(list, max)
	for _, e := range shown {
		fmt.Fprintf(sb, "\n📸 <b>%s</b>\n", html.EscapeString(e.File))
		fmt.Fprintf(sb, "   <code>%d 词</code> · %s\n", e.Count, stamp(e.At))
		writePhrase(sb, e.Words, perLine)
	}
	if omitted > 0 {
		fmt.Fprintf(sb, "\n<i>…另有 %d 张未列出</i>\n", omitted)
	}
}

// writeSuspected renders the near-miss section.
//
// The wording matters: "识别到 14 词，缺 2 词" tells the operator what to look
// for in the image, where "最长连续 10 词" is an implementation detail.
//
// NOTE: with no <a href> or <pre> around it, <code> renders monospace inline.
func writeSuspected(sb *strings.Builder, list []Entry, max int) {
	shown, omitted := cut(list, max)
	for _, e := range shown {
		fmt.Fprintf(sb, "\n📸 <b>%s</b>\n", html.EscapeString(e.File))
		missing := 0
		if e.ListWords > 0 && e.Longest > 0 {
			// A 12-word phrase needs 12 in a row; anything shorter is short by
			// that many. Report against 12, the common case.
			if e.Longest < 12 {
				missing = 12 - e.Longest
			}
		}
		fmt.Fprintf(sb, "   <code>识别到 %d 词</code>", e.ListWords)
		if missing > 0 {
			fmt.Fprintf(sb, " · <code>缺 %d 词</code>", missing)
		} else if e.Longest >= 12 {
			// Twelve or more in a row but still no checksum match: one of them
			// was misread, not missing.
			sb.WriteString(" · <code>有词被认错</code>")
		}
		sb.WriteString("\n")
		if len(e.Words) > 0 {
			writePhrase(sb, e.Words, 4)
		}
	}
	if omitted > 0 {
		fmt.Fprintf(sb, "\n<i>…另有 %d 张未列出</i>\n", omitted)
	}
}

// writePhrase wraps the words for readability and escapes them.
func writePhrase(sb *strings.Builder, words []string, perLine int) {
	if len(words) == 0 || perLine < 1 {
		return
	}
	sb.WriteString("   ")
	for i, w := range words {
		if i > 0 {
			if i%perLine == 0 {
				sb.WriteString("\n   ")
			} else {
				sb.WriteString(" ")
			}
		}
		sb.WriteString(html.EscapeString(w))
	}
	sb.WriteString("\n")
}

// cut applies the per-section cap.
func cut(list []Entry, max int) ([]Entry, int) {
	if max > 0 && len(list) > max {
		return list[:max], len(list) - max
	}
	return list, 0
}

// stamp renders the hit time as HH:MM in the local zone.
func stamp(t time.Time) string {
	if t.IsZero() {
		return "--:--"
	}
	return t.Format("15:04")
}

// Send flushes the digest through a Telegram sender. Safe to call when nothing
// is queued.
func (d *Digest) Send(ctx context.Context, tg *Telegram, now time.Time) (int, error) {
	d.mu.Lock()
	n := d.total()
	d.mu.Unlock()
	if n == 0 {
		return 0, nil
	}

	msg := d.Take(now)
	if msg == "" {
		return 0, nil
	}
	if tg == nil {
		return 0, nil
	}
	if err := tg.SendHTML(ctx, msg); err != nil {
		return 0, err
	}
	return n, nil
}
