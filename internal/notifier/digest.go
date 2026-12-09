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
type Digest struct {
	// FlushAt sends as soon as this many entries are queued.
	FlushAt int
	// Interval sends whatever is queued after this long, even if below FlushAt.
	Interval time.Duration
	// MaxEntries caps how many hits one message lists; the rest are counted.
	MaxEntries int
	// Header is the first line of every digest.
	Header string

	mu      sync.Mutex
	entries []Entry
	lastAt  time.Time
}

// Entry is one hit inside a digest.
type Entry struct {
	File  string
	Path  string
	Words []string
	Count int
	At    time.Time
}

func NewDigest() *Digest {
	return &Digest{
		FlushAt:    20,
		Interval:   10 * time.Minute,
		MaxEntries: 100,
		Header:     "助记词批量命中",
	}
}

// Add queues an entry and reports whether the buffer is now full.
func (d *Digest) Add(e Entry) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.At.IsZero() {
		e.At = time.Now()
	}
	d.entries = append(d.entries, e)
	return len(d.entries) >= d.FlushAt
}

// Len reports the queue depth.
func (d *Digest) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.entries)
}

// Due reports whether the flush interval has elapsed and there is something to
// send.
func (d *Digest) Due(now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.entries) == 0 {
		return false
	}
	if d.lastAt.IsZero() {
		return now.Sub(d.entries[0].At) >= d.Interval
	}
	return now.Sub(d.lastAt) >= d.Interval
}

// Take drains the queue and renders one message. Returns empty string when the
// queue is empty, which the caller treats as nothing to send.
func (d *Digest) Take(now time.Time) string {
	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.entries) == 0 {
		return ""
	}
	entries := d.entries
	d.entries = nil
	d.lastAt = now

	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\n", d.Header)
	fmt.Fprintf(&sb, "数量: %d\n", len(entries))
	if len(entries) > 0 {
		span := now.Sub(entries[0].At).Round(time.Second)
		fmt.Fprintf(&sb, "跨度: %s\n", span)
	}
	sb.WriteString(strings.Repeat("-", 24))
	sb.WriteString("\n")

	shown := entries
	omitted := 0
	if d.MaxEntries > 0 && len(entries) > d.MaxEntries {
		shown = entries[:d.MaxEntries]
		omitted = len(entries) - d.MaxEntries
	}

	for i, e := range shown {
		fmt.Fprintf(&sb, "%d. %s\n", i+1, e.File)
		if len(e.Words) > 0 {
			fmt.Fprintf(&sb, "   %d词: %s\n", e.Count, strings.Join(e.Words, " "))
		}
	}
	if omitted > 0 {
		fmt.Fprintf(&sb, "\n还有 %d 条未列出（超出单条上限）\n", omitted)
	}
	return sb.String()
}

// Send flushes the digest through a Telegram sender. Safe to call when nothing
// is queued.
func (d *Digest) Send(ctx context.Context, tg *Telegram, now time.Time) (int, error) {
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
	return strings.Count(msg, "\n") + 1, nil
}
