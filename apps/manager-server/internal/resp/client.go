package resp

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	DefaultMaxEntryBytes    int64 = 4 << 20  // 4 MiB per RESP string/bulk entry
	DefaultMaxResponseBytes int64 = 32 << 20 // 32 MiB per RESP POP reply
	DefaultMaxArrayElements int   = 1024     // max elements in generic RESP array/subscription frame
	DefaultMaxArrayDepth    int   = 8        // max nesting depth in generic RESP array frames
)

type Client struct {
	conn             net.Conn
	reader           *bufio.Reader
	timeout          time.Duration
	subscribed       bool
	poisoned         atomic.Bool
	partialFrame     atomic.Bool
	MaxEntryBytes    int64
	MaxResponseBytes int64
	MaxArrayElements int
	MaxArrayDepth    int
}

// AtIdleBoundary reports whether the stream is not poisoned, did not stop
// mid-frame, and has no unread buffered bytes awaiting framing. Callers must
// invoke it from the single reader goroutine (not concurrently with Read*).
func (c *Client) AtIdleBoundary() bool {
	if c == nil || c.poisoned.Load() || c.partialFrame.Load() {
		return false
	}
	return c.reader == nil || c.reader.Buffered() == 0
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

func (c *Client) maxArrayElements() int {
	if c != nil && c.MaxArrayElements > 0 {
		return c.MaxArrayElements
	}
	return DefaultMaxArrayElements
}

func (c *Client) maxArrayDepth() int {
	if c != nil && c.MaxArrayDepth > 0 {
		return c.MaxArrayDepth
	}
	return DefaultMaxArrayDepth
}

var ErrUnsupportedSubscribe = errors.New("RESP server does not support SUBSCRIBE")
var ErrNonRESPProtocol = errors.New("non-RESP protocol response")

// ErrUncertainPop marks a RESP Pop failure after the LPOP/RPOP command started
// writing to the socket without a clean protocol error frame.
var ErrUncertainPop = errors.New("RESP pop outcome is uncertain")

func IsUncertainPop(err error) bool {
	return errors.Is(err, ErrUncertainPop)
}

// ErrStreamPoisoned marks a RESP client whose wire stream is desynchronized
// after a framing/budget/depth/count error or a mid-frame read failure/timeout.
var ErrStreamPoisoned = errors.New("RESP stream is poisoned")

func IsStreamPoisoned(err error) bool {
	return errors.Is(err, ErrStreamPoisoned)
}

func (c *Client) Poisoned() bool {
	return c != nil && c.poisoned.Load()
}

func (c *Client) poison() {
	if c == nil {
		return
	}
	c.poisoned.Store(true)
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func isNetTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// ErrorReply is a Redis error frame: the server answered and refused. It is
// typed rather than formatted so a caller can tell "this credential was not
// accepted" from "the connection broke", which is the difference between a
// terminal refusal and a retry.
type ErrorReply struct {
	Message string
}

func (e *ErrorReply) Error() string { return e.Message }

func Dial(rawURL string, skipTLSVerify bool) (*Client, error) {
	return DialContext(context.Background(), rawURL, skipTLSVerify)
}

func DialContext(ctx context.Context, rawURL string, skipTLSVerify bool) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	upstream, err := parseURL(rawURL)
	if err != nil {
		return nil, err
	}
	host := upstream.Host
	if !strings.Contains(host, ":") {
		if upstream.Scheme == "https" {
			host += ":443"
		} else {
			host += ":80"
		}
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	if upstream.Scheme == "https" {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config: &tls.Config{
				ServerName:         upstream.Hostname(),
				InsecureSkipVerify: skipTLSVerify,
			},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", host)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, reader: bufio.NewReader(conn), timeout: 30 * time.Second}, nil
}

func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Client) Auth(key string) error {
	value, err := c.Do("AUTH", key)
	if err != nil {
		return err
	}
	if text, ok := value.(string); ok && strings.EqualFold(text, "OK") {
		return nil
	}
	return fmt.Errorf("unexpected RESP AUTH reply: %v", value)
}

func (c *Client) Pop(queue string, side string, count int) ([]string, error) {
	if c == nil || c.conn == nil {
		return nil, errors.New("RESP client is closed")
	}
	if c.poisoned.Load() {
		return nil, ErrStreamPoisoned
	}
	if c.subscribed {
		return nil, errors.New("RESP client is in subscribe mode")
	}
	if count <= 0 {
		count = 1
	}
	command := "RPOP"
	if strings.EqualFold(side, "left") || strings.EqualFold(side, "lpop") {
		command = "LPOP"
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return nil, err
	}
	n, err := c.conn.Write(encodeCommand([]string{command, queue, strconv.Itoa(count)}))
	if err != nil {
		if n > 0 {
			c.poison()
			return nil, fmt.Errorf("%w: %w", ErrUncertainPop, err)
		}
		return nil, err
	}
	return c.readPopReply(count)
}

// readPopReply preserves the verified prefix of a destructive POP. Unlike the
// generic RESP reader it accepts only the flat string array (or scalar/null)
// used by the queue. Never allocate an array from an untrusted length.
func (c *Client) readPopReply(count int) ([]string, error) {
	var items []string
	if count <= 0 {
		count = 1
	}
	remaining := c.maxResponseBytes()
	maxEntry := c.maxEntryBytes()
	uncertain := func() ([]string, error) {
		c.poison()
		return items, fmt.Errorf("%w: incomplete or invalid RESP pop response", ErrUncertainPop)
	}
	prefix, err := c.reader.Peek(1)
	if err != nil {
		return uncertain()
	}
	if prefix[0] == '-' {
		// A complete top-level error frame is a refusal, not a receipt.
		_, _ = c.reader.ReadByte()
		line, err := c.readPopHeader()
		if err != nil {
			return uncertain()
		}
		return nil, &ErrorReply{Message: line}
	}
	if prefix[0] != '*' {
		value, present, err := c.readPopString(maxEntry, &remaining)
		if err != nil {
			return uncertain()
		}
		if present && value != "" {
			items = append(items, value)
		}
		return items, nil
	}
	_, _ = c.reader.ReadByte()
	line, err := c.readPopHeader()
	if err != nil {
		return uncertain()
	}
	length, err := strconv.Atoi(line)
	if err != nil || length < -1 {
		return uncertain()
	}
	if length == -1 {
		return nil, nil
	}
	for j := 0; j < length; j++ {
		if count > 0 && j >= count {
			return uncertain()
		}
		value, present, err := c.readPopString(maxEntry, &remaining)
		if err != nil {
			return uncertain()
		}
		if present {
			items = append(items, value)
		}
	}
	return items, nil
}

// readPopHeader validates framing without allocating based on a declared size.
func (c *Client) readPopHeader() (string, error) {
	line, err := c.reader.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	if len(line) < 2 || line[len(line)-2] != '\r' {
		return "", errors.New("invalid RESP line terminator")
	}
	return string(line[:len(line)-2]), nil
}

func (c *Client) readBoundedLine(limit int64) (string, error) {
	var buf strings.Builder
	for {
		chunk, err := c.reader.ReadSlice('\n')
		if int64(buf.Len()+len(chunk)) > limit+2 {
			return "", errors.New("RESP line exceeds byte budget")
		}
		buf.Write(chunk)
		if err == nil {
			s := buf.String()
			if len(s) < 2 || s[len(s)-2] != '\r' {
				return "", errors.New("invalid RESP line terminator")
			}
			return s[:len(s)-2], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return "", err
		}
	}
}

func (c *Client) readPopString(maxEntry int64, remaining *int64) (string, bool, error) {
	prefix, err := c.reader.ReadByte()
	if err != nil {
		return "", false, err
	}
	switch prefix {
	case '+':
		limit := maxEntry
		if *remaining < limit {
			limit = *remaining
		}
		line, err := c.readBoundedLine(limit)
		if err != nil {
			return "", false, err
		}
		*remaining -= int64(len(line))
		return line, true, nil
	case '_':
		line, err := c.readPopHeader()
		if err != nil || line != "" {
			return "", false, errors.New("invalid RESP null")
		}
		return "", false, nil
	case '$':
		line, err := c.readPopHeader()
		if err != nil {
			return "", false, err
		}
		length, err := strconv.ParseInt(line, 10, 64)
		if err != nil || length < -1 {
			return "", false, errors.New("invalid RESP bulk length")
		}
		if length == -1 {
			return "", false, nil
		}
		if length > maxEntry || length > *remaining {
			return "", false, errors.New("RESP bulk payload exceeds byte budget")
		}
		var payload strings.Builder
		if _, err := io.CopyN(&payload, c.reader, length); err != nil {
			return "", false, err
		}
		var end [2]byte
		if _, err := io.ReadFull(c.reader, end[:]); err != nil || end != [2]byte{'\r', '\n'} {
			return "", false, errors.New("invalid RESP bulk terminator")
		}
		*remaining -= length
		return payload.String(), true, nil
	default:
		return "", false, errors.New("unexpected RESP pop entry type")
	}
}

func (c *Client) Do(args ...string) (any, error) {
	if c == nil || c.conn == nil {
		return nil, errors.New("RESP client is closed")
	}
	if c.poisoned.Load() {
		return nil, ErrStreamPoisoned
	}
	if c.subscribed {
		return nil, errors.New("RESP client is in subscribe mode")
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return nil, err
	}
	if n, err := c.conn.Write(encodeCommand(args)); err != nil {
		if n > 0 {
			c.poison()
		}
		return nil, err
	}
	return c.readValueMode(false)
}

func (c *Client) Subscribe(channel string) error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	if c.poisoned.Load() {
		return ErrStreamPoisoned
	}
	if c.subscribed {
		return errors.New("RESP client is already in subscribe mode")
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return err
	}
	if n, err := c.conn.Write(encodeCommand([]string{"SUBSCRIBE", channel})); err != nil {
		if n > 0 {
			c.poison()
		}
		return err
	}
	value, err := c.readValueMode(false)
	if err != nil {
		var replyErr *ErrorReply
		if errors.As(err, &replyErr) {
			lower := strings.ToLower(replyErr.Message)
			if strings.Contains(lower, "unknown command") ||
				strings.Contains(lower, "unsupported") ||
				strings.Contains(lower, "disabled") ||
				strings.Contains(lower, "not enabled") ||
				strings.Contains(lower, "home mode") {
				return fmt.Errorf("%w: %w", ErrUnsupportedSubscribe, err)
			}
		}
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unknown command") ||
			strings.Contains(lower, "unsupported") ||
			strings.Contains(lower, "home mode") {
			return fmt.Errorf("%w: %w", ErrUnsupportedSubscribe, err)
		}
		return err
	}
	frame, ok := value.([]any)
	if !ok || len(frame) < 3 {
		return fmt.Errorf("unexpected SUBSCRIBE response: %v", value)
	}
	kind, _ := frame[0].(string)
	name, _ := frame[1].(string)
	if !strings.EqualFold(kind, "subscribe") || name != channel {
		return fmt.Errorf("unexpected SUBSCRIBE response: %v", value)
	}
	c.subscribed = true
	return c.conn.SetDeadline(time.Time{})
}

func (c *Client) ReadMessage() (string, string, error) {
	channel, payload, _, err := c.readMessage(false)
	return channel, payload, err
}

func (c *Client) ReadMessageOrPong() (string, string, bool, error) {
	return c.readMessage(true)
}

func (c *Client) readMessage(returnPong bool) (string, string, bool, error) {
	if c == nil || c.conn == nil {
		return "", "", false, errors.New("RESP client is closed")
	}
	if c.poisoned.Load() {
		return "", "", false, ErrStreamPoisoned
	}
	if !c.subscribed {
		return "", "", false, errors.New("RESP client is not in subscribe mode")
	}
	for {
		value, err := c.readValueMode(true)
		if err != nil {
			return "", "", false, err
		}
		switch frame := value.(type) {
		case []any:
			if len(frame) == 0 {
				continue
			}
			kind, _ := frame[0].(string)
			switch strings.ToLower(kind) {
			case "message":
				if len(frame) < 3 {
					return "", "", false, fmt.Errorf("invalid message frame: %v", frame)
				}
				channel, _ := frame[1].(string)
				payload, _ := frame[2].(string)
				return channel, payload, false, nil
			case "pong":
				if returnPong {
					return "", "", true, nil
				}
				continue
			case "subscribe", "unsubscribe":
				continue
			default:
				return "", "", false, fmt.Errorf("unsupported subscribe frame: %v", frame)
			}
		case string:
			if strings.EqualFold(frame, "PONG") {
				if returnPong {
					return "", "", true, nil
				}
				continue
			}
			return "", "", false, fmt.Errorf("unexpected RESP value: %q", frame)
		default:
			return "", "", false, fmt.Errorf("unexpected RESP frame type: %T", frame)
		}
	}
}

func (c *Client) SendSubscribePing() error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	if c.poisoned.Load() {
		return ErrStreamPoisoned
	}
	if !c.subscribed {
		return errors.New("RESP client is not in subscribe mode")
	}
	if _, err := c.conn.Write(encodeCommand([]string{"PING"})); err != nil {
		c.poison()
		return err
	}
	return nil
}

func (c *Client) SetReadDeadline(t time.Time) error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	return c.conn.SetReadDeadline(t)
}

func encodeCommand(args []string) []byte {
	var builder strings.Builder
	builder.WriteByte('*')
	builder.WriteString(strconv.Itoa(len(args)))
	builder.WriteString("\r\n")
	for _, arg := range args {
		builder.WriteByte('$')
		builder.WriteString(strconv.Itoa(len(arg)))
		builder.WriteString("\r\n")
		builder.WriteString(arg)
		builder.WriteString("\r\n")
	}
	return []byte(builder.String())
}

func (c *Client) readValue() (any, error) {
	return c.readValueMode(true)
}

func (c *Client) readValueMode(allowIdleTimeout bool) (any, error) {
	if c == nil || c.conn == nil {
		return nil, errors.New("RESP client is closed")
	}
	if c.poisoned.Load() {
		return nil, ErrStreamPoisoned
	}
	remaining := c.maxResponseBytes()
	remainingElements := c.maxArrayElements()
	consumed := false
	value, err := c.readValueBounded(&remaining, &remainingElements, 0, &consumed)
	if err == nil {
		c.partialFrame.Store(false)
		return value, nil
	}
	var replyErr *ErrorReply
	if errors.As(err, &replyErr) {
		c.partialFrame.Store(false)
		return nil, err
	}
	idleBoundary := !consumed && (c.reader == nil || c.reader.Buffered() == 0)
	closedErr := errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
	if allowIdleTimeout && idleBoundary && (isNetTimeout(err) || closedErr) {
		c.partialFrame.Store(false)
		return nil, err
	}
	if !idleBoundary {
		c.partialFrame.Store(true)
	}
	c.poison()
	if isNetTimeout(err) {
		return nil, fmt.Errorf("%w: read timeout: %v", ErrStreamPoisoned, err)
	}
	if closedErr {
		return nil, fmt.Errorf("%w: %v", ErrStreamPoisoned, err)
	}
	return nil, fmt.Errorf("%w: %w", ErrStreamPoisoned, err)
}

func (c *Client) readValueBounded(remaining *int64, remainingElements *int, depth int, consumed *bool) (any, error) {
	if remaining != nil && *remaining < 1 {
		return nil, errors.New("RESP response exceeds byte budget")
	}
	prefix, err := c.reader.ReadByte()
	if err != nil {
		return nil, err
	}
	if consumed != nil {
		*consumed = true
	}
	if remaining != nil {
		*remaining--
	}
	switch prefix {
	case '+':
		return c.readLineBounded(remaining)
	case '-':
		line, err := c.readLineBounded(remaining)
		if err != nil {
			return nil, err
		}
		return nil, &ErrorReply{Message: line}
	case ':':
		line, err := c.readLineBounded(remaining)
		if err != nil {
			return nil, err
		}
		return strconv.ParseInt(line, 10, 64)
	case '$':
		return c.readBulkStringBounded(remaining)
	case '*':
		return c.readArrayBounded(remaining, remainingElements, depth, consumed)
	case '_':
		line, err := c.readLineBounded(remaining)
		if err != nil {
			return nil, err
		}
		if line != "" {
			return nil, errors.New("invalid RESP null")
		}
		return nil, nil
	default:
		if depth == 0 {
			return nil, fmt.Errorf("%w: unsupported RESP prefix %q", ErrNonRESPProtocol, prefix)
		}
		return nil, fmt.Errorf("unsupported RESP prefix %q", prefix)
	}
}

func (c *Client) readLineBounded(remaining *int64) (string, error) {
	limit := c.maxEntryBytes()
	if remaining != nil {
		if *remaining < 2 {
			return "", errors.New("RESP line exceeds byte budget")
		}
		if *remaining-2 < limit {
			limit = *remaining - 2
		}
	}
	line, err := c.readBoundedLine(limit)
	if err != nil {
		return "", err
	}
	if remaining != nil {
		*remaining -= int64(len(line) + 2)
	}
	return line, nil
}

func (c *Client) readBulkStringBounded(remaining *int64) (any, error) {
	line, err := c.readLineBounded(remaining)
	if err != nil {
		return nil, err
	}
	length, err := strconv.ParseInt(line, 10, 64)
	if err != nil || length < -1 {
		return nil, errors.New("invalid RESP bulk length")
	}
	if length == -1 {
		return nil, nil
	}
	if length > c.maxEntryBytes() {
		return nil, errors.New("RESP bulk string exceeds byte budget")
	}
	if remaining != nil && (*remaining < 2 || length > *remaining-2) {
		return nil, errors.New("RESP bulk string exceeds byte budget")
	}
	var payload strings.Builder
	if _, err := io.CopyN(&payload, c.reader, length); err != nil {
		return nil, err
	}
	var end [2]byte
	if _, err := io.ReadFull(c.reader, end[:]); err != nil {
		return nil, err
	}
	if end != [2]byte{'\r', '\n'} {
		return nil, errors.New("invalid RESP bulk terminator")
	}
	if remaining != nil {
		*remaining -= length + 2
	}
	return payload.String(), nil
}

func (c *Client) readArrayBounded(remaining *int64, remainingElements *int, depth int, consumed *bool) (any, error) {
	if depth >= c.maxArrayDepth() {
		return nil, errors.New("RESP array exceeds nesting depth budget")
	}
	line, err := c.readLineBounded(remaining)
	if err != nil {
		return nil, err
	}
	length, err := strconv.Atoi(line)
	if err != nil || length < -1 {
		return nil, errors.New("invalid RESP array length")
	}
	if length == -1 {
		return nil, nil
	}
	if remainingElements != nil {
		if length > *remainingElements {
			return nil, errors.New("RESP array exceeds element budget")
		}
		*remainingElements -= length
	} else if length > c.maxArrayElements() {
		return nil, errors.New("RESP array exceeds element budget")
	}
	result := make([]any, 0, min(length, 64))
	for range length {
		value, err := c.readValueBounded(remaining, remainingElements, depth+1, consumed)
		if err != nil {
			var replyErr *ErrorReply
			if errors.As(err, &replyErr) {
				return nil, fmt.Errorf("unexpected nested RESP error frame: %s", replyErr.Message)
			}
			return nil, err
		}
		result = append(result, value)
	}
	return result, nil
}

func parseURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("upstream URL is empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("invalid upstream URL %q", raw)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("unsupported upstream scheme %q", parsed.Scheme)
	}
	return parsed, nil
}
