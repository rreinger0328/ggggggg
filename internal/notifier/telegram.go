package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Telegram posts messages to one chat. Messages are rate limited to 1/s and
// retried with the server's own retry_after on 429.
type Telegram struct {
	Token   string
	ChatID  string
	BaseURL string
	Client  *http.Client
	// MinGap is the minimum spacing between sends. 1.1s clears Telegram's
	// per-chat ceiling; tests shorten it.
	MinGap time.Duration

	last time.Time
}

func New(token, chatID string) *Telegram {
	return &Telegram{
		Token:   token,
		ChatID:  chatID,
		BaseURL: "https://api.telegram.org",
		Client:  &http.Client{Timeout: 30 * time.Second},
		MinGap:  1100 * time.Millisecond,
	}
}

// Send posts plain text. Kept for callers that do not need formatting.
func (t *Telegram) Send(ctx context.Context, text string) error {
	return t.send(ctx, text, "")
}

// SendHTML posts text with HTML formatting enabled.
//
// Every caller must escape its own values: an unescaped '<' or '&' in a
// filename makes Telegram reject the whole message with 400, losing the batch.
func (t *Telegram) SendHTML(ctx context.Context, text string) error {
	return t.send(ctx, text, "HTML")
}

// SendPhoto uploads an image with an HTML caption.
//
// Uses multipart, not a URL reference: the file lives on local disk and there is
// no public URL to hand Telegram. Caption limit is 1024 characters, shorter than
// a text message, so callers must keep captions terse.
func (t *Telegram) SendPhoto(ctx context.Context, path, caption string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read photo: %w", err)
	}

	const maxAttempts = 4
	backoff := time.Second

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		t.throttle(ctx)

		retryAfter, fatal, perr := t.postPhoto(ctx, filepath.Base(path), data, caption)
		if perr == nil {
			return nil
		}
		if fatal {
			return perr
		}
		wait := backoff
		if retryAfter > 0 {
			wait = retryAfter + 500*time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff *= 2
	}
	return fmt.Errorf("telegram sendPhoto failed after %d attempts", maxAttempts)
}

func (t *Telegram) postPhoto(ctx context.Context, name string, data []byte, caption string) (time.Duration, bool, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)

	if err := w.WriteField("chat_id", t.ChatID); err != nil {
		return 0, true, err
	}
	if caption != "" {
		if err := w.WriteField("caption", caption); err != nil {
			return 0, true, err
		}
		if err := w.WriteField("parse_mode", "HTML"); err != nil {
			return 0, true, err
		}
	}

	part, err := w.CreateFormFile("photo", name)
	if err != nil {
		return 0, true, err
	}
	if _, err := part.Write(data); err != nil {
		return 0, true, err
	}
	if err := w.Close(); err != nil {
		return 0, true, err
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendPhoto", t.BaseURL, t.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return 0, true, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := t.Client.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	if resp.StatusCode == http.StatusOK {
		return 0, false, nil
	}

	var apiResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	_ = json.Unmarshal(raw, &apiResp)

	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return time.Duration(apiResp.Parameters.RetryAfter) * time.Second, false,
			fmt.Errorf("telegram 429: %s", apiResp.Description)
	case resp.StatusCode >= 500:
		return 0, false, fmt.Errorf("telegram %d: %s", resp.StatusCode, apiResp.Description)
	default:
		return 0, true, fmt.Errorf("telegram %d: %s", resp.StatusCode, apiResp.Description)
	}
}

func (t *Telegram) send(ctx context.Context, text, parseMode string) error {
	const maxAttempts = 4
	var backoff = time.Second

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		t.throttle(ctx)

		err, retryAfter, fatal := t.post(ctx, text, parseMode)
		if err == nil {
			return nil
		}
		if fatal {
			return err
		}
		wait := backoff
		if retryAfter > 0 {
			wait = retryAfter + 500*time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff *= 2
	}
	return fmt.Errorf("telegram send failed after %d attempts", maxAttempts)
}

func (t *Telegram) throttle(ctx context.Context) {
	gap := t.MinGap
	if gap <= 0 {
		gap = 1100 * time.Millisecond
	}
	if !t.last.IsZero() {
		if d := gap - time.Since(t.last); d > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	t.last = time.Now()
}

func (t *Telegram) post(ctx context.Context, text, parseMode string) (err error, retryAfter time.Duration, fatal bool) {
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", t.BaseURL, t.Token)

	// Chunk at 4096 runes, the API limit. Mnemonic + filename never gets there,
	// but a batch summary might.
	for _, chunk := range chunkText(text, 3900) {
		form := url.Values{}
		form.Set("chat_id", t.ChatID)
		form.Set("text", chunk)
		form.Set("disable_web_page_preview", "true")
		if parseMode != "" {
			form.Set("parse_mode", parseMode)
		}

		req, rerr := http.NewRequestWithContext(ctx, http.MethodPost,
			endpoint, bytes.NewBufferString(form.Encode()))
		if rerr != nil {
			return rerr, 0, true
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, derr := t.Client.Do(req)
		if derr != nil {
			return derr, 0, false
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			continue
		}

		var apiResp struct {
			OK          bool   `json:"ok"`
			Description string `json:"description"`
			Parameters  struct {
				RetryAfter int `json:"retry_after"`
			} `json:"parameters"`
		}
		_ = json.Unmarshal(body, &apiResp)

		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			return fmt.Errorf("telegram 429: %s", apiResp.Description),
				time.Duration(apiResp.Parameters.RetryAfter) * time.Second, false
		case resp.StatusCode >= 500:
			return fmt.Errorf("telegram %d: %s", resp.StatusCode, apiResp.Description), 0, false
		case resp.StatusCode >= 400 && resp.StatusCode < 500:
			return fmt.Errorf("telegram %d: %s", resp.StatusCode, apiResp.Description), 0, true
		default:
			return fmt.Errorf("telegram unexpected %d: %s", resp.StatusCode, string(body)), 0, true
		}
	}
	return nil, 0, false
}

// chunkText splits on rune boundaries, preferring newlines so a message never
// cuts a filename in half.
func chunkText(s string, limit int) []string {
	if len([]rune(s)) <= limit {
		return []string{s}
	}
	var out []string
	r := []rune(s)
	for len(r) > 0 {
		if len(r) <= limit {
			out = append(out, string(r))
			break
		}
		cut := limit
		if idx := strings.LastIndex(string(r[:limit]), "\n"); idx > limit/2 {
			cut = len([]rune(string(r[:limit])[:idx]))
		}
		out = append(out, string(r[:cut]))
		r = r[cut:]
	}
	return out
}

// EscapeHTML is unused by the plain-text path but exported for callers that
// switch parse_mode on.
func EscapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// formatRetry renders a duration for log lines.
func formatRetry(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
}
