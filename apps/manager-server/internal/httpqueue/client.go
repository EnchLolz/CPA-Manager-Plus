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

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
)

var ErrUnsupported = errors.New("http usage queue is unsupported")

// ErrUncertainPop marks a Pop failure where the request may already have
// reached the upstream handler and removed events from the queue.
var ErrUncertainPop = errors.New("usage queue pop outcome is uncertain")

// IsUncertainPop reports whether err came from a Pop attempt that may have
// removed items from the upstream queue before failing.
func IsUncertainPop(err error) bool {
	return errors.Is(err, ErrUncertainPop)
}

// ErrRejected reports a usage queue request the CPA refused as unauthenticated.
// It is the transport-level form of a refused management credential: the server
// answered, so retrying the same request is another failed authentication.
var ErrRejected = errors.New("usage queue rejected the management credential")

type StatusError struct {
	StatusCode int
	Status     string
	Body       string
	Uncertain  bool
}

// Error reports only the upstream status line. It never includes Body so raw
// upstream error bodies cannot reach collector status or operator-facing error
// surfaces; Body stays available for local diagnostics only.
func (e *StatusError) Error() string {
	return "usage queue request failed: " + e.Status
}

// Unwrap makes a refused credential recognizable without matching on the status
// text, so a caller stops collecting instead of retrying.
func (e *StatusError) Unwrap() error {
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
		return ErrRejected
	}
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
		HTTPClient: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// defaultHTTPClient is the bounded-timeout, redirect-refusing client used when a
// Client has no explicit HTTPClient so an upstream 3xx can never replay the
// Bearer management credential against a redirect target.
func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Client) Pop(ctx context.Context, count int) ([]string, error) {
	if count <= 0 {
		count = 1
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	items, status, err := c.popAt(ctx, count, c.endpoint)
	if status != 0 && isLegacyFallbackStatus(status) {
		// Only a server that predates the v8 usage queue route answers 404/405 to
		// the v8 path; every other status, transport error and uncertain response
		// stays terminal so a destructive pop is never replayed on a second path.
		items, _, err = c.popAt(ctx, count, c.legacyEndpoint)
	}
	return items, err
}

func (c *Client) popAt(ctx context.Context, count int, endpointFor func(int) (string, error)) ([]string, int, error) {
	endpoint, err := endpointFor(count)
	if err != nil {
		return nil, 0, err
	}
	var sentOnWire atomic.Bool
	reqCtx := ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	reqCtx = httptrace.WithClientTrace(reqCtx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) {
			sentOnWire.Store(true)
		},
		WroteHeaders: func() {
			sentOnWire.Store(true)
		},
		WroteRequest: func(httptrace.WroteRequestInfo) {
			sentOnWire.Store(true)
		},
	})
	// A GET with a nil body is treated by net/http as replayable, so Transport
	// silently re-sends it on a new connection when a reused keep-alive socket
	// drops before response headers; for a destructive POP that replays and
	// loses the first pop's events. A non-nil body that is not http.NoBody
	// makes outgoingLength() return -1 (no keep-alive retry), while the
	// transfer writer probes immediate io.EOF and omits both Content-Length and
	// Transfer-Encoding: chunked on the wire, so keep-alive reuse still works.
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nonReplayableEmptyBody{})
	if err != nil {
		return nil, 0, err
	}
	req.GetBody = nil
	req.ContentLength = 0
	if c.ManagementKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.ManagementKey)
	}

	client := c.HTTPClient
	if client == nil {
		client = defaultHTTPClient()
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, 0, classifyDoError(ctx != nil && ctx.Err() != nil && !sentOnWire.Load(), sentOnWire.Load(), err)
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		if isUnsupportedStatus(res.StatusCode) {
			return nil, res.StatusCode, fmt.Errorf("%w: %s", ErrUnsupported, res.Status)
		}
		uncertain := res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden
		return nil, res.StatusCode, &StatusError{
			StatusCode: res.StatusCode,
			Status:     res.Status,
			Body:       strings.TrimSpace(string(body)),
			Uncertain:  uncertain,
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
	uncertain := func() ([]string, int, error) {
		return items, 0, fmt.Errorf("%w: incomplete or invalid usage queue response", ErrUncertainPop)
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
	return items, res.StatusCode, nil
}

// nonReplayableEmptyBody is an empty request body that net/http cannot probe
// for replayability before sending. It is deliberately not http.NoBody.
type nonReplayableEmptyBody struct{}

func (nonReplayableEmptyBody) Read([]byte) (int, error) { return 0, io.EOF }
func (nonReplayableEmptyBody) Close() error             { return nil }

func classifyDoError(ctxCanceledBeforeDo bool, sentOnWire bool, err error) error {
	if err == nil || ctxCanceledBeforeDo || !sentOnWire {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUncertainPop, err)
}

const (
	usageQueueV8Path = "/v8/management/observability/usage/queue"
	usageQueueV0Path = "/v0/management/usage-queue"
)

func (c *Client) endpoint(count int) (string, error) {
	return c.endpointAt(usageQueueV8Path, count)
}

func (c *Client) legacyEndpoint(count int) (string, error) {
	return c.endpointAt(usageQueueV0Path, count)
}

func (c *Client) endpointAt(path string, count int) (string, error) {
	// The strict validator refuses credentials, query strings, fragments and
	// non-http(s) schemes before the path is concatenated into an outbound
	// request line. Loopback and RFC1918 hosts stay allowed for local/Docker CPA.
	base, err := cpa.ValidateBaseURL(c.BaseURL)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(base + path)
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

// isLegacyFallbackStatus reports the statuses that prove an upstream CPA predates
// the v8 usage queue route. Anything else, including authentication refusals and
// transport errors, is never retried on another path.
func isLegacyFallbackStatus(status int) bool {
	return status == http.StatusNotFound || status == http.StatusMethodNotAllowed
}
