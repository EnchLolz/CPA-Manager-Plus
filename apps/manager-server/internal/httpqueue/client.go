package httpqueue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var ErrUnsupported = errors.New("http usage queue is unsupported")

// ErrUncertainPop marks a response that may have removed events upstream.
var ErrUncertainPop = errors.New("usage queue pop outcome is uncertain")

func IsUncertainPop(err error) bool {
	return errors.Is(err, ErrUncertainPop)
}

type StatusError struct {
	StatusCode int
	Status     string
	Body       string
	Uncertain  bool
}

func (e *StatusError) Error() string {
	if e.Body == "" {
		return "usage queue request failed: " + e.Status
	}
	return "usage queue request failed: " + e.Status + ": " + e.Body
}

func (e *StatusError) Unwrap() error {
	if e.Uncertain {
		return ErrUncertainPop
	}
	return nil
}
const (
	DefaultMaxEntryBytes    int64 = 4 << 20  // 4 MiB per usage event entry
	DefaultMaxResponseBytes int64 = 32 << 20 // 32 MiB per consuming POP response
)


type Client struct {
	BaseURL          string
	ManagementKey    string
	HTTPClient       *http.Client
	MaxEntryBytes    int64
	MaxResponseBytes int64
}

func (c *Client) maxEntryBytes() int64 {
	if c != nil && c.MaxEntryBytes > 0 {
		return c.MaxEntryBytes
	}
	return DefaultMaxEntryBytes
}

func (c *Client) maxResponseBytes() int64 {
	if c != nil && c.MaxResponseBytes > 0 {
		return c.MaxResponseBytes
	}
	return DefaultMaxResponseBytes
}

func New(baseURL string, managementKey string) *Client {
	return &Client{
		BaseURL:       strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		ManagementKey: strings.TrimSpace(managementKey),
		HTTPClient:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) Pop(ctx context.Context, count int) ([]string, error) {
	if count <= 0 {
		count = 1
	}
	endpoint, err := c.endpoint(count)
	if err != nil {
		return nil, err
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var sentOnWire atomic.Bool
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { sentOnWire.Store(true) },
		WroteHeaders: func() { sentOnWire.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { sentOnWire.Store(true) },
	})
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if c.ManagementKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.ManagementKey)
	}

	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		if sentOnWire.Load() {
			return nil, fmt.Errorf("%w: %w", ErrUncertainPop, err)
		}
		return nil, err
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		if isUnsupportedStatus(res.StatusCode) {
			return nil, fmt.Errorf("%w: %s", ErrUnsupported, res.Status)
		}
		return nil, &StatusError{
			StatusCode: res.StatusCode,
			Status:     res.Status,
			Body:       strings.TrimSpace(string(body)),
			Uncertain:  res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden,
		}
	}

	// Decode one entry at a time under explicit entry and cumulative response
	// byte budgets so a truncated or oversized consuming response cannot OOM
	// or erase entries that have already been fully decoded. The caller must
	// persist the returned prefix even when the outcome remains uncertain.
	maxEntry := c.maxEntryBytes()
	maxResp := c.maxResponseBytes()
	limited := &io.LimitedReader{R: res.Body, N: maxResp + 1}
	decoder := json.NewDecoder(limited)
	var items []string
	var totalBytes int64
	uncertain := func() ([]string, error) {
		return items, fmt.Errorf("%w: incomplete or invalid usage queue response", ErrUncertainPop)
	}
	opening, err := decoder.Token()
	if err != nil {
		return uncertain()
	}
	if opening != nil {
		if opening != json.Delim('[') {
			return uncertain()
		}
		for received := 0; decoder.More(); received++ {
			// Count every wire entry, including null or empty placeholders.
			// Do not decode beyond the destructive request's item budget.
			if received >= count {
				return uncertain()
			}
			var entry json.RawMessage
			if err := decoder.Decode(&entry); err != nil {
				return uncertain()
			}
			trimmed := bytes.TrimSpace(entry)
			if int64(len(trimmed)) > maxEntry || totalBytes+int64(len(trimmed)) > maxResp {
				return uncertain()
			}
			totalBytes += int64(len(trimmed))
			if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
				continue
			}
			if trimmed[0] == '"' {
				var payload string
				if err := json.Unmarshal(trimmed, &payload); err != nil {
					return uncertain()
				}
				if strings.TrimSpace(payload) != "" {
					items = append(items, payload)
				}
				continue
			}
			if trimmed[0] != '{' {
				return uncertain()
			}
			items = append(items, string(trimmed))
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return uncertain()
		}
	}
	// A second JSON value or non-whitespace tail is not a complete receipt.
	if _, err := decoder.Token(); err != io.EOF || limited.N == 0 {
		return uncertain()
	}
	return items, nil
}

func (c *Client) endpoint(count int) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return "", errors.New("upstream URL is empty")
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	parsed, err := url.Parse(base + "/v0/management/usage-queue")
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("count", strconv.Itoa(count))
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func isUnsupportedStatus(status int) bool {
	return status == http.StatusNotFound ||
		status == http.StatusMethodNotAllowed ||
		status == http.StatusNotImplemented
}
