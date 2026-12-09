package notifier

import (
	"context"
	"fmt"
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
// Confirmed hits and suspected ones are kept in separate lists and rendered in
// separate sections: a suspected image has not passed the checksum, and mixing
// it into the confirmed list would make every entry untrustworthy.
type Digest struct {
	// FlushAt sends as soon as this many entries are queued (either kind).
	FlushAt int
	// Interval sends whatever is queued after this long, even if below FlushAt.
	Interval time.Duration
	// MaxEntries caps how many hits one section lists; the rest are counted.
	MaxEntries int
	// Header is the first line of every digest.
	Header string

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
		FlushAt:    20,
		Interval:   10 * time.Minute,
		MaxEntries: 100,
		Header:     "助记词扫描汇总",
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

// oldestLocked returns the timestamp of the oldest queued entry. Caller holds
// the lock.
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

// Take drains the queue and renders one message. Returns empty string when
// there is nothing to send.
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
	fmt.Fprintf(&sb, "%s\n", d.Header)
	fmt.Fprintf(&sb, "确认: %d   疑似: %d\n", len(confirmed), len(suspects))
	sb.WriteString(strings.Repeat("=", 24))
	sb.WriteString("\n")

	if len(confirmed) > 0 {
		sb.WriteString("\n【确认命中】checksum 通过\n")
		writeEntries(&sb, confirmed, d.MaxEntries, true)
	}

	if len(suspects) > 0 {
		sb.WriteString("\n【疑似命中】OCR 近似但未通过校验，请看原图确认\n")
		writeEntries(&sb, suspects, d.MaxEntries, false)
	}

	if len(suspects) > 0 {
		sb.WriteString("\n提示: 疑似项通常是拍摄倾斜、摩尔纹或对焦不清导致识别的词出错。\n")
	}
	return sb.String()
}

// writeEntries renders one section. Confirmed entries print their phrase;
// suspected entries print the closest run and how many words were recognised.
func writeEntries(sb *strings.Builder, list []Entry, max int, withPhrase bool) {
	shown := list
	omitted := 0
	if max > 0 && len(list) > max {
		shown = list[:max]
		omitted = len(list) - max
	}
	for i, e := range shown {
		fmt.Fprintf(sb, "%d. %s\n", i+1, e.File)
		if withPhrase {
			if len(e.Words) > 0 {
				fmt.Fprintf(sb, "   %d词: %s\n", e.Count, strings.Join(e.Words, " "))
			}
			continue
		}
		// Suspected: report how close it got, not a fake phrase.
		if e.Longest > 0 {
			fmt.Fprintf(sb, "   最长连续 %d 词 / 共识别 %d 个词表词\n", e.Longest, e.ListWords)
		}
		if len(e.Words) > 0 {
			fmt.Fprintf(sb, "   近似: %s\n", strings.Join(e.Words, " "))
		}
	}
	if omitted > 0 {
		fmt.Fprintf(sb, "   还有 %d 条未列出（超出单条上限）\n", omitted)
	}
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
	if err := tg.Send(ctx, msg); err != nil {
		return 0, err
	}
	return n, nil
}
