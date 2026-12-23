package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
		return Result{Err: fmt.Errorf("webhook %s: %w", sub.Name, scrub(err))}
	}
	timestamp := strconv.FormatInt(s.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ralph-webhook")
	req.Header.Set("X-Ralph-Event", string(e.Type))
	req.Header.Set("X-Ralph-Delivery", deliveryID)
	req.Header.Set("X-Ralph-Timestamp", timestamp)
	req.Header.Set("X-Ralph-Signature", Sign([]byte(secret), timestamp, body))

	resp, err := s.Client.Do(req)
	if err != nil {
		return Result{Err: fmt.Errorf("webhook %s: %w", sub.Name, scrub(err))}
	}
	defer func() { _ = resp.Body.Close() }()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, s.MaxResponse))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, s.MaxResponse))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return Result{Status: resp.StatusCode}
	}
	// A receiver holds the secret and may echo it, and the error is stored,
	// logged and shown. It is removed before truncating can split it.
	data = bytes.ReplaceAll(data, []byte(secret), []byte("[redacted]"))
	if len(data) > errorBodyLimit {
		data = data[:errorBodyLimit]
	}
	msg := fmt.Sprintf("webhook %s: HTTP %d", sub.Name, resp.StatusCode)
	if text := strings.TrimSpace(string(data)); text != "" {
		msg += ": " + text
	} else if readErr != nil {
		msg += ": " + readErr.Error()
	}
	return Result{Status: resp.StatusCode, Err: errors.New(msg)}
}

// scrub drops the request URL that net/http adds to its errors, keeping the
// scheme, host and path only where the error still names it.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err
}
