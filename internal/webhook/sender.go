package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/event"
)

const errorBodyLimit = 512

// Sign returns the signature of a request body sent at timestamp.
func Sign(secret []byte, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// DeliveryID names one event sent to one subscription, the same on every retry.
func DeliveryID(eventID, subscriptionID int64) string {
	return strconv.FormatInt(eventID, 10) + "." + strconv.FormatInt(subscriptionID, 10)
}

// Sender posts signed events to webhook URLs.
type Sender struct {
	Client      *http.Client
	Now         func() time.Time
	Timeout     time.Duration
	MaxResponse int64
}

// NewSender returns a Sender that does not follow redirects.
func NewSender() *Sender {
	return &Sender{
		Client: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Now:         func() time.Time { return time.Now().UTC() },
		Timeout:     10 * time.Second,
		MaxResponse: 4096,
	}
}

// Result is the outcome of one send. Status is 0 when no response arrived.
type Result struct {
	Status int
	Err    error
}

// Send posts e to sub.URL, signed with secret. Any 2xx status is success.
func (s *Sender) Send(ctx context.Context, sub Subscription, secret string, e event.Event, deliveryID string) Result {
	if secret == "" {
		return Result{Err: fmt.Errorf("webhook %s: secret is empty", sub.Name)}
	}
	body, err := json.Marshal(e)
	if err != nil {
		return Result{Err: fmt.Errorf("webhook %s: encode event: %w", sub.Name, err)}
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.URL, bytes.NewReader(body))
	if err != nil {
		// The parse error quotes parts of the URL.
		return Result{Err: fmt.Errorf("webhook %s: the URL is not valid", sub.Name)}
	}
	hidden := hiddenParts(req.URL, secret)
	timestamp := strconv.FormatInt(s.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ralph-webhook")
	req.Header.Set("X-Ralph-Event", string(e.Type))
	req.Header.Set("X-Ralph-Delivery", deliveryID)
	req.Header.Set("X-Ralph-Timestamp", timestamp)
	req.Header.Set("X-Ralph-Signature", Sign([]byte(secret), timestamp, body))

	resp, err := s.Client.Do(req)
	if err != nil {
		// A transport error can quote what the receiver sent.
		return Result{Err: fmt.Errorf("webhook %s: %w", sub.Name, redactError(scrub(err), hidden))}
	}
	defer func() { _ = resp.Body.Close() }()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, s.MaxResponse))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, s.MaxResponse))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return Result{Status: resp.StatusCode}
	}
	// A receiver knows the secret and the URL and may echo them, and the error
	// is stored, logged and shown. They are removed before truncating can split
	// them.
	text := redact(string(data), hidden)
	if readErr != nil || int64(len(data)) >= s.MaxResponse {
		text = trimPartial(text, hidden)
	}
	if len(text) > errorBodyLimit {
		text = text[:errorBodyLimit]
	}
	msg := fmt.Sprintf("webhook %s: HTTP %d", sub.Name, resp.StatusCode)
	if text = strings.TrimSpace(text); text != "" {
		msg += ": " + text
	} else if readErr != nil {
		msg += ": " + redact(readErr.Error(), hidden)
	}
	return Result{Status: resp.StatusCode, Err: errors.New(msg)}
}

// hiddenParts returns what an error must not repeat, longest first so that no
// part is left over from a shorter one inside it.
func hiddenParts(u *url.URL, secret string) []string {
	parts := []string{secret, u.RawQuery}
	if query, err := url.QueryUnescape(u.RawQuery); err == nil {
		parts = append(parts, query)
	}
	if path := u.EscapedPath(); path != "/" {
		parts = append(parts, path, u.Path)
	}
	if u.User != nil {
		name := u.User.Username()
		password, _ := u.User.Password()
		// The form net/http sends them in.
		parts = append(parts, password, base64.StdEncoding.EncodeToString([]byte(name+":"+password)))
		if password == "" {
			// A token is often given as the user name.
			parts = append(parts, name)
		}
	}
	parts = slices.DeleteFunc(parts, func(p string) bool { return p == "" })
	slices.SortStableFunc(parts, func(a, b string) int { return len(b) - len(a) })
	return parts
}

// redact replaces every hidden part of s in one pass, so that no replacement is
// itself replaced.
func redact(s string, hidden []string) string {
	pairs := make([]string, 0, 2*len(hidden))
	for _, h := range hidden {
		pairs = append(pairs, h, "[redacted]")
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// trimPartial drops the start of a hidden part from the end of a cut-off body,
// which redacting earlier parts can move within the error limit.
func trimPartial(s string, hidden []string) string {
	cut := 0
	for _, h := range hidden {
		for n := min(len(h)-1, len(s)); n > cut; n-- {
			if strings.HasSuffix(s, h[:n]) {
				cut = n
				break
			}
		}
	}
	return s[:len(s)-cut]
}

// redactError keeps err, and so what it wraps, unless its text holds a hidden
// part.
func redactError(err error, hidden []string) error {
	if text := redact(err.Error(), hidden); text != err.Error() {
		return errors.New(text)
	}
	return err
}

// scrub drops the request URL that net/http adds to its errors.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err
}
