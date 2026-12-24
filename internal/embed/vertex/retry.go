package vertex

import (
	"context"
	"errors"
	"net/http"
	"time"

	"google.golang.org/genai"
)

const (
	maxRetries    = 3
	retryInfoType = "type.googleapis.com/google.rpc.RetryInfo"
)

// request embeds one text, retrying temporary failures while the context's
// deadline leaves time to wait. It returns the last failure.
func (c *Client) request(ctx context.Context, client *genai.Client, text, taskType string) (*genai.EmbedContentResponse, error) {
	for retry := 0; ; retry++ {
		resp, err := client.Models.EmbedContent(ctx, c.cfg.Model, genai.Text(text), c.requestConfig(taskType))
		if err == nil {
			return resp, nil
		}
		delay, ok := retryDelay(err, retry)
		if !ok {
			return nil, err
		}
		if deadline, ok := ctx.Deadline(); ok && delay >= time.Until(deadline) {
			return nil, err
		}
		if c.sleep(ctx, delay) != nil {
			return nil, err
		}
	}
}

// retryDelay says whether to retry after err, having retried `retry` times, and
// how long to wait first. The wait Google asks for wins over the backoff.
func retryDelay(err error, retry int) (time.Duration, bool) {
	var e genai.APIError
	if retry >= maxRetries || !errors.As(err, &e) {
		return 0, false
	}
	switch e.Code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
	default:
		return 0, false
	}
	for _, detail := range e.Details {
		if detail["@type"] != retryInfoType {
			continue
		}
		s, _ := detail["retryDelay"].(string)
		if delay, err := time.ParseDuration(s); err == nil && delay >= 0 {
			return delay, true
		}
	}
	return time.Second << retry, true
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
