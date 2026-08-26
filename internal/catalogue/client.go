package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	maxAttempts      = 3
	maxResponseBytes = 32 << 20
)

type politeClient struct {
	http        *http.Client
	userAgent   string
	minInterval time.Duration
	prepare     func(ctx context.Context, req *http.Request) error
	mu          sync.Mutex
	last        time.Time
}

func newPoliteClient(userAgent string, minInterval time.Duration) *politeClient {
	return &politeClient{
		http:        &http.Client{Timeout: 30 * time.Second},
		userAgent:   userAgent,
		minInterval: minInterval,
	}
}

func (c *politeClient) wait(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delay := c.minInterval - time.Since(c.last)
	if delay > 0 {
		if err := sleep(ctx, delay); err != nil {
			return err
		}
	}
	c.last = time.Now()
	return nil
}

func (c *politeClient) get(ctx context.Context, url string) ([]byte, error) {
	var lastErr error
	for attempt := range maxAttempts {
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
		body, retryAfter, err := c.attempt(ctx, url)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if retryAfter == 0 {
			return nil, err
		}
		if err := sleep(ctx, backoff(retryAfter, attempt)); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("gave up after %d attempts: %w", maxAttempts, lastErr)
}

func (c *politeClient) attempt(ctx context.Context, url string) ([]byte, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	if c.prepare != nil {
		if err := c.prepare(ctx, req); err != nil {
			return nil, 0, err
		}
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, time.Second, fmt.Errorf("get %s: %w", url, err)
	}
	defer resp.Body.Close()

	return readResponse(resp, url)
}

func backoff(retryAfter time.Duration, attempt int) time.Duration {
	return retryAfter * time.Duration(1<<attempt)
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

func parseRetryAfter(value string) time.Duration {
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 1 {
		return time.Second
	}
	return time.Duration(seconds) * time.Second
}

func decode[T any](body []byte) (T, error) {
	var target T
	if err := json.Unmarshal(body, &target); err != nil {
		return target, fmt.Errorf("decode response: %w", err)
	}
	return target, nil
}

func readResponse(resp *http.Response, url string) ([]byte, time.Duration, error) {
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, parseRetryAfter(resp.Header.Get("Retry-After")), fmt.Errorf("rate limited by %s", url)
	case resp.StatusCode >= 500:
		return nil, time.Second, fmt.Errorf("upstream %s returned %s", url, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return nil, 0, fmt.Errorf("upstream %s returned %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, time.Second, fmt.Errorf("read %s: %w", url, err)
	}
	return body, 0, nil
}
