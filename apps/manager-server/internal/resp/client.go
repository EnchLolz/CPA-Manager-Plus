package resp

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultMaxEntryBytes    int64 = 4 << 20  // 4 MiB per RESP string/bulk entry
	DefaultMaxResponseBytes int64 = 32 << 20 // 32 MiB per RESP POP reply
	DefaultMaxArrayElements int   = 1024     // max elements in generic RESP array/subscription frame
)

type Client struct {
	conn             net.Conn
	reader           *bufio.Reader
	timeout          time.Duration
	subscribed       bool
	MaxEntryBytes    int64
	MaxResponseBytes int64
	MaxArrayElements int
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

var ErrUnsupportedSubscribe = errors.New("RESP server does not support SUBSCRIBE")

// ErrUncertainPop indicates a consuming command may have removed events.
var ErrUncertainPop = errors.New("RESP pop outcome is uncertain")

func IsUncertainPop(err error) bool {
	return errors.Is(err, ErrUncertainPop)
}

func Dial(rawURL string, skipTLSVerify bool) (*Client, error) {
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
		serverName := upstream.Hostname()
		conn, err = tls.DialWithDialer(dialer, "tcp", host, &tls.Config{
			ServerName:         serverName,
			InsecureSkipVerify: skipTLSVerify,
		})
	} else {
		conn, err = dialer.Dial("tcp", host)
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
	return nil
}

func (c *Client) Pop(queue string, side string, count int) ([]string, error) {
	if c == nil || c.conn == nil {
		return nil, errors.New("RESP client is closed")
	}
	if c.subscribed {
		return nil, errors.New("RESP client is in subscribe mode")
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
	remaining := c.maxResponseBytes()
	maxEntry := c.maxEntryBytes()
	uncertain := func() ([]string, error) {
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
		return nil, errors.New(line)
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
	if c.subscribed {
		return nil, errors.New("RESP client is in subscribe mode")
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return nil, err
	}
	if _, err := c.conn.Write(encodeCommand(args)); err != nil {
		return nil, err
	}
	return c.readValue()
}

func (c *Client) Subscribe(channel string) error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	if c.subscribed {
		return errors.New("RESP client is already in subscribe mode")
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return err
	}
	if _, err := c.conn.Write(encodeCommand([]string{"SUBSCRIBE", channel})); err != nil {
		return err
	}
	value, err := c.readValue()
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unknown command") || strings.Contains(lower, "unsupported") {
			return ErrUnsupportedSubscribe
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
	if c == nil || c.conn == nil {
		return "", "", errors.New("RESP client is closed")
	}
	if !c.subscribed {
		return "", "", errors.New("RESP client is not in subscribe mode")
	}
	for {
		value, err := c.readValue()
		if err != nil {
			return "", "", err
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
					return "", "", fmt.Errorf("invalid message frame: %v", frame)
				}
				channel, _ := frame[1].(string)
				payload, _ := frame[2].(string)
				return channel, payload, nil
			case "subscribe", "unsubscribe", "pong":
				continue
			default:
				return "", "", fmt.Errorf("unsupported subscribe frame: %v", frame)
			}
		case string:
			if strings.EqualFold(frame, "PONG") {
				continue
			}
			return "", "", fmt.Errorf("unexpected RESP value: %q", frame)
		default:
			return "", "", fmt.Errorf("unexpected RESP frame type: %T", frame)
		}
	}
}

func (c *Client) SendSubscribePing() error {
	if c == nil || c.conn == nil {
		return errors.New("RESP client is closed")
	}
	if !c.subscribed {
		return errors.New("RESP client is not in subscribe mode")
	}
	_, err := c.conn.Write(encodeCommand([]string{"PING"}))
	return err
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
	prefix, err := c.reader.ReadByte()
	if err != nil {
		return nil, err
	}
	switch prefix {
	case '+':
		return c.readLine()
	case '-':
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		return nil, errors.New(line)
	case ':':
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		return strconv.ParseInt(line, 10, 64)
	case '$':
		return c.readBulkString()
	case '*':
		return c.readArray()
	case '_':
		_, err := c.readLine()
		return nil, err
	default:
		return nil, fmt.Errorf("unsupported RESP prefix %q", prefix)
	}
}

func (c *Client) readLine() (string, error) {
	return c.readBoundedLine(c.maxEntryBytes())
}

func (c *Client) readBulkString() (any, error) {
	line, err := c.readLine()
	if err != nil {
		return nil, err
	}
	length, err := strconv.ParseInt(line, 10, 64)
	if err != nil {
		return nil, err
	}
	if length < 0 {
		return nil, nil
	}
	if length > c.maxEntryBytes() {
		return nil, errors.New("RESP bulk string exceeds byte budget")
	}
	var payload strings.Builder
	if _, err := io.CopyN(&payload, c.reader, length); err != nil {
		return nil, err
	}
	var end [2]byte
	if _, err := io.ReadFull(c.reader, end[:]); err != nil || end != [2]byte{'\r', '\n'} {
		return nil, errors.New("invalid RESP bulk terminator")
	}
	return payload.String(), nil
}

func (c *Client) readArray() (any, error) {
	line, err := c.readLine()
	if err != nil {
		return nil, err
	}
	length, err := strconv.Atoi(line)
	if err != nil {
		return nil, err
	}
	if length < 0 {
		return nil, nil
	}
	if length > c.maxArrayElements() {
		return nil, errors.New("RESP array exceeds element budget")
	}
	result := make([]any, 0, length)
	for range length {
		value, err := c.readValue()
		if err != nil {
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
