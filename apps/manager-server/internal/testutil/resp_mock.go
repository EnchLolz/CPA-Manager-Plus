package testutil

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// MockRESPOptions configures a reusable mock RESP (and optional dual-protocol
// HTTP+RESP) server for collector and fresh/upgrade integration tests.
type MockRESPOptions struct {
	ExpectedKey     string
	PreAuthGreeting string
	RejectSubscribe string
	RejectPop       string
	TLSConfig       *tls.Config
	HTTPHandler     http.Handler
	OnSubscribe     func(channel string)
	// CheckAuthFunc optionally overrides ExpectedKey for per-test dynamic validation.
	CheckAuthFunc func(key string) bool
	// PopFunc optionally overrides the built-in queue pop; popped items are returned with optional error message.
	PopFunc func(command, queue string, count int) (items []string, errMsg string, reject bool)
	// BeforePop optionally runs inside the pre-pop phase of LPOP/RPOP before
	// queue items are popped (e.g. to inject dial errors, uncertain outages, or
	// hold/block queue access). Returning rejected=true sends rejectMsg as the
	// RESP error reply without popping.
	BeforePop func(command, queue string, count int) (rejectMsg string, rejected bool)
	// BeforePing optionally runs when PING arrives before the default PONG reply
	// is written (for example, to interleave a live Pub/Sub message ahead of PONG).
	// Returning handled=true skips the default PONG write.
	BeforePing func(subscribed bool, writeRaw func(string) error) (handled bool)
	// RawPopHandler optionally handles LPOP/RPOP directly on conn (for deterministic
	// partial-reply / cancellation tests). Returning handled=true skips default framing.
	RawPopHandler func(cmd, queue string, count int, conn net.Conn) (handled bool)
}

// MockPopCall records a single LPOP/RPOP invocation observed by MockRESPServer.
type MockPopCall struct {
	Command string
	Queue   string
	Count   int
	ConnID  int32
}

// MockSubscribeCall records a single SUBSCRIBE invocation observed by MockRESPServer.
type MockSubscribeCall struct {
	Channel string
	ConnID  int32
}

// MockRESPServer emulates CPA's RESP Pub/Sub + list-pop queue protocol (and
// optionally multiplexes HTTP management requests on the same TCP port).
type MockRESPServer struct {
	ln          net.Listener
	httpSrv     *http.Server
	httpConns   chan net.Conn
	httpDone    chan struct{}
	opts        MockRESPOptions
	nextConnID  atomic.Int32
	closed      atomic.Bool
	closeOnce   sync.Once
	dropAuth    atomic.Bool
	dropMidPop  atomic.Bool
	rejectSubMu sync.RWMutex
	rejectSub   string
	rejectPop   string

	mu           sync.Mutex
	queue        []string
	commands     []string
	authCalls    int
	pingCalls    int
	subCalls     []MockSubscribeCall
	popCalls     []MockPopCall
	subscribers  map[int32]*mockSubscriber
	activeConns  map[net.Conn]struct{}
	subscribeCh  chan string
	popNotified  chan MockPopCall
}

type mockSubscriber struct {
	connID   int32
	channel  string
	conn     net.Conn
	writeMu  sync.Mutex
	ackSent  bool
	buffered []string
}

// NewMockRESPServer starts a pure RESP mock server supporting AUTH, SUBSCRIBE,
// PING, LPOP, and RPOP.
func NewMockRESPServer(t testing.TB, opts MockRESPOptions) *MockRESPServer {
	t.Helper()
	return startMockRESPServer(t, opts)
}

// NewDualProtoCPAServer starts a single-port HTTP + RESP server matching CPA's
// dual-protocol listener on management upstream ports.
func NewDualProtoCPAServer(t testing.TB, httpHandler http.Handler, opts MockRESPOptions) *MockRESPServer {
	t.Helper()
	opts.HTTPHandler = httpHandler
	return startMockRESPServer(t, opts)
}

func startMockRESPServer(t testing.TB, opts MockRESPOptions) *MockRESPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock RESP server: %v", err)
	}
	if opts.TLSConfig != nil {
		ln = tls.NewListener(ln, opts.TLSConfig)
	}
	s := &MockRESPServer{
		ln:          ln,
		opts:        opts,
		rejectSub:   opts.RejectSubscribe,
		rejectPop:   opts.RejectPop,
		subscribers: make(map[int32]*mockSubscriber),
		activeConns: make(map[net.Conn]struct{}),
		subscribeCh: make(chan string, 32),
		popNotified: make(chan MockPopCall, 64),
	}
	if opts.HTTPHandler != nil {
		s.httpConns = make(chan net.Conn, 64)
		s.httpDone = make(chan struct{})
		s.httpSrv = &http.Server{Handler: opts.HTTPHandler}
		go func() {
			_ = s.httpSrv.Serve(&chanListener{addr: ln.Addr(), ch: s.httpConns, done: s.httpDone})
		}()
	}
	go s.acceptLoop()
	t.Cleanup(s.Close)
	return s
}

func (s *MockRESPServer) URL() string {
	scheme := "http"
	if s.opts.TLSConfig != nil {
		scheme = "https"
	}
	return scheme + "://" + s.ln.Addr().String()
}

func (s *MockRESPServer) Addr() string {
	return s.ln.Addr().String()
}

// HTTPHandler returns the HTTP handler served on the multiplexed port (if any).
func (s *MockRESPServer) HTTPHandler() http.Handler {
	return s.opts.HTTPHandler
}

func (s *MockRESPServer) Close() {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		_ = s.ln.Close()
		if s.httpSrv != nil {
			_ = s.httpSrv.Close()
		}
		s.mu.Lock()
		for conn := range s.activeConns {
			_ = conn.Close()
		}
		s.activeConns = make(map[net.Conn]struct{})
		s.subscribers = make(map[int32]*mockSubscriber)
		s.mu.Unlock()
	})
}

func (s *MockRESPServer) SetRejectSubscribe(msg string) {
	s.rejectSubMu.Lock()
	s.rejectSub = msg
	s.rejectSubMu.Unlock()
}

func (s *MockRESPServer) SetRejectPop(msg string) {
	s.rejectSubMu.Lock()
	s.rejectPop = msg
	s.rejectSubMu.Unlock()
}

func (s *MockRESPServer) SetDropAfterAuth(drop bool) {
	s.dropAuth.Store(drop)
}

func (s *MockRESPServer) SetDropMidPop(drop bool) {
	s.dropMidPop.Store(drop)
}

func (s *MockRESPServer) Enqueue(items ...string) {
	s.mu.Lock()
	s.queue = append(s.queue, items...)
	s.mu.Unlock()
}

func (s *MockRESPServer) QueueLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}

func (s *MockRESPServer) Publish(channel, payload string) int {
	s.mu.Lock()
	targets := make([]*mockSubscriber, 0, len(s.subscribers))
	for _, sub := range s.subscribers {
		if channel == "" || sub.channel == channel {
			targets = append(targets, sub)
		}
	}
	s.mu.Unlock()

	delivered := 0
	for _, sub := range targets {
		ch := sub.channel
		if channel != "" {
			ch = channel
		}
		frame := fmt.Sprintf("*3\r\n$7\r\nmessage\r\n$%d\r\n%s\r\n$%d\r\n%s\r\n", len(ch), ch, len(payload), payload)
		sub.writeMu.Lock()
		var err error
		if !sub.ackSent {
			sub.buffered = append(sub.buffered, frame)
		} else {
			_, err = io.WriteString(sub.conn, frame)
		}
		sub.writeMu.Unlock()
		if err == nil {
			delivered++
		}
	}
	return delivered
}

func (s *MockRESPServer) WriteRawToSubscribers(raw string) int {
	s.mu.Lock()
	targets := make([]*mockSubscriber, 0, len(s.subscribers))
	for _, sub := range s.subscribers {
		targets = append(targets, sub)
	}
	s.mu.Unlock()
	written := 0
	for _, sub := range targets {
		sub.writeMu.Lock()
		var err error
		if !sub.ackSent {
			sub.buffered = append(sub.buffered, raw)
		} else {
			_, err = io.WriteString(sub.conn, raw)
		}
		sub.writeMu.Unlock()
		if err == nil {
			written++
		}
	}
	return written
}

func (s *MockRESPServer) DropSubscribers() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.subscribers))
	for _, sub := range s.subscribers {
		conns = append(conns, sub.conn)
	}
	s.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

func (s *MockRESPServer) SubscribersCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subscribers)
}

func (s *MockRESPServer) SubscribeCh() <-chan string {
	return s.subscribeCh
}

func (s *MockRESPServer) PopCh() <-chan MockPopCall {
	return s.popNotified
}

func (s *MockRESPServer) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *MockRESPServer) SubCalls() []MockSubscribeCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]MockSubscribeCall(nil), s.subCalls...)
}

func (s *MockRESPServer) PopCalls() []MockPopCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]MockPopCall(nil), s.popCalls...)
}

func (s *MockRESPServer) AuthCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authCalls
}

func (s *MockRESPServer) PingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pingCalls
}

func (s *MockRESPServer) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		if s.closed.Load() {
			_ = conn.Close()
			return
		}
		s.mu.Lock()
		s.activeConns[conn] = struct{}{}
		s.mu.Unlock()
		go s.serveConn(conn)
	}
}

func (s *MockRESPServer) serveConn(conn net.Conn) {
	connID := s.nextConnID.Add(1)
	br := bufio.NewReader(conn)
	if s.opts.HTTPHandler != nil {
		if b, err := br.Peek(1); err == nil && len(b) > 0 && b[0] != '*' {
			wrapped := &peekConn{Conn: conn, br: br}
			select {
			case s.httpConns <- wrapped:
			case <-s.httpDone:
				_ = wrapped.Close()
			}
			return
		}
	}

	defer func() {
		s.mu.Lock()
		delete(s.activeConns, conn)
		delete(s.subscribers, connID)
		s.mu.Unlock()
		_ = conn.Close()
	}()

	var sub *mockSubscriber
	writeLine := func(raw string) error {
		if sub != nil {
			sub.writeMu.Lock()
			defer sub.writeMu.Unlock()
		}
		_, err := io.WriteString(conn, raw)
		return err
	}

	if s.opts.PreAuthGreeting != "" {
		msg := s.opts.PreAuthGreeting
		if !strings.HasSuffix(msg, "\r\n") {
			msg += "\r\n"
		}
		if !strings.HasPrefix(msg, "-") {
			msg = "-" + msg
		}
		_ = writeLine(msg)
		return
	}

	authed := s.opts.ExpectedKey == ""
	for {
		args, err := readMockRESPCommand(br)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])
		s.mu.Lock()
		s.commands = append(s.commands, cmd)
		s.mu.Unlock()

		switch cmd {
		case "AUTH":
			s.mu.Lock()
			s.authCalls++
			s.mu.Unlock()
			key := ""
			if len(args) > 1 {
				key = args[1]
			}
			accepted := s.opts.ExpectedKey == ""
			if s.opts.CheckAuthFunc != nil {
				accepted = s.opts.CheckAuthFunc(key)
			} else if s.opts.ExpectedKey != "" {
				accepted = key == s.opts.ExpectedKey
			}
			if !accepted {
				_ = writeLine("-ERR invalid management key\r\n")
				return
			}
			authed = true
			if s.dropAuth.Load() {
				return
			}
			if err := writeLine("+OK\r\n"); err != nil {
				return
			}
		case "PING":
			s.mu.Lock()
			s.pingCalls++
			s.mu.Unlock()
			if s.opts.BeforePing != nil && s.opts.BeforePing(sub != nil, writeLine) {
				continue
			}
			// Match CPA's RESP Pub/Sub PONG frame (*2\r\n$4\r\npong\r\n$0\r\n\r\n)
			// when subscribed and simple +PONG otherwise.
			pongFrame := "+PONG\r\n"
			if sub != nil {
				pongFrame = "*2\r\n$4\r\npong\r\n$0\r\n\r\n"
			}
			if err := writeLine(pongFrame); err != nil {
				return
			}
		case "SUBSCRIBE":
			if !authed {
				_ = writeLine("-NOAUTH Authentication required.\r\n")
				return
			}
			s.rejectSubMu.RLock()
			rejectMsg := s.rejectSub
			s.rejectSubMu.RUnlock()
			if rejectMsg != "" {
				if !strings.HasPrefix(rejectMsg, "-") {
					rejectMsg = "-" + rejectMsg
				}
				if !strings.HasSuffix(rejectMsg, "\r\n") {
					rejectMsg += "\r\n"
				}
				_ = writeLine(rejectMsg)
				return
			}
			ch := "usage"
			if len(args) > 1 {
				ch = args[1]
			}
			s.mu.Lock()
			s.subCalls = append(s.subCalls, MockSubscribeCall{Channel: ch, ConnID: connID})
			sub = &mockSubscriber{connID: connID, channel: ch, conn: conn}
			s.subscribers[connID] = sub
			s.mu.Unlock()
			if s.opts.OnSubscribe != nil {
				s.opts.OnSubscribe(ch)
			}
			ackFrame := fmt.Sprintf("*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
			sub.writeMu.Lock()
			_, err := io.WriteString(conn, ackFrame)
			if err == nil {
				for _, frame := range sub.buffered {
					if _, err = io.WriteString(conn, frame); err != nil {
						break
					}
				}
			}
			sub.buffered = nil
			sub.ackSent = true
			sub.writeMu.Unlock()
			if err != nil {
				return
			}
			select {
			case s.subscribeCh <- ch:
			default:
			}
		case "LPOP", "RPOP":
			if !authed {
				_ = writeLine("-NOAUTH Authentication required.\r\n")
				return
			}
			s.rejectSubMu.RLock()
			rejectPop := s.rejectPop
			s.rejectSubMu.RUnlock()
			if rejectPop != "" {
				if !strings.HasPrefix(rejectPop, "-") {
					rejectPop = "-" + rejectPop
				}
				if !strings.HasSuffix(rejectPop, "\r\n") {
					rejectPop += "\r\n"
				}
				_ = writeLine(rejectPop)
				return
			}
			q := "usage"
			if len(args) > 1 {
				q = args[1]
			}
			count := 1
			if len(args) > 2 {
				if n, perr := strconv.Atoi(args[2]); perr == nil && n > 0 {
					count = n
				}
			}
			call := MockPopCall{Command: cmd, Queue: q, Count: count, ConnID: connID}
			if s.opts.RawPopHandler != nil {
				s.mu.Lock()
				s.popCalls = append(s.popCalls, call)
				s.mu.Unlock()
				if s.opts.RawPopHandler(cmd, q, count, conn) {
					return
				}
			}
			if s.opts.BeforePop != nil {
				rejectMsg, rejected := s.opts.BeforePop(cmd, q, count)
				if rejected {
					if !strings.HasPrefix(rejectMsg, "-") {
						rejectMsg = "-" + rejectMsg
					}
					if !strings.HasSuffix(rejectMsg, "\r\n") {
						rejectMsg += "\r\n"
					}
					_ = writeLine(rejectMsg)
					continue
				}
			}
			s.mu.Lock()
			s.popCalls = append(s.popCalls, call)
			var popped []string
			var rejectMsg string
			rejected := false
			if s.opts.PopFunc == nil && len(s.queue) > 0 {
				// Match CPA's PopOldest(count) FIFO ordering for both LPOP and RPOP.
				n := min(count, len(s.queue))
				popped = append([]string(nil), s.queue[:n]...)
				s.queue = append([]string(nil), s.queue[n:]...)
			}
			s.mu.Unlock()
			if s.opts.PopFunc != nil {
				popped, rejectMsg, rejected = s.opts.PopFunc(cmd, q, count)
				rejected = rejected || strings.HasPrefix(strings.TrimSpace(rejectMsg), "-") || (rejectMsg != "" && popped == nil)
			}
			if rejected {
				if !strings.HasPrefix(rejectMsg, "-") {
					rejectMsg = "-" + rejectMsg
				}
				if !strings.HasSuffix(rejectMsg, "\r\n") {
					rejectMsg += "\r\n"
				}
				_ = writeLine(rejectMsg)
				continue
			}
			select {
			case s.popNotified <- call:
			default:
			}
			if s.dropMidPop.Load() {
				_ = writeLine("*2\r\n$5\r\nvalid")
				return
			}
			if len(popped) == 0 {
				if err := writeLine("*-1\r\n"); err != nil {
					return
				}
				continue
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "*%d\r\n", len(popped))
			for _, item := range popped {
				fmt.Fprintf(&sb, "$%d\r\n%s\r\n", len(item), item)
			}
			if err := writeLine(sb.String()); err != nil {
				return
			}
		default:
			_ = writeLine(fmt.Sprintf("-ERR unknown command '%s'\r\n", cmd))
		}
	}
}

func readMockRESPCommand(reader *bufio.Reader) ([]string, error) {
	header, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	header = strings.TrimSpace(header)
	if header == "" {
		return nil, nil
	}
	if !strings.HasPrefix(header, "*") {
		return strings.Fields(header), nil
	}
	count, err := strconv.Atoi(header[1:])
	if err != nil || count <= 0 {
		return nil, fmt.Errorf("invalid RESP array header %q", header)
	}
	args := make([]string, 0, count)
	for range count {
		lenLine, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimSpace(lenLine)
		if !strings.HasPrefix(lenLine, "$") {
			return nil, fmt.Errorf("invalid RESP bulk header %q", lenLine)
		}
		n, err := strconv.Atoi(lenLine[1:])
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid RESP bulk length %q", lenLine)
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(reader, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:n]))
	}
	return args, nil
}

type peekConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *peekConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}

type chanListener struct {
	addr      net.Addr
	ch        <-chan net.Conn
	done      chan struct{}
	closeOnce sync.Once
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case conn, ok := <-l.ch:
		if !ok {
			return nil, net.ErrClosed
		}
		return conn, nil
	}
}

func (l *chanListener) Close() error {
	l.closeOnce.Do(func() {
		if l.done != nil {
			close(l.done)
		}
	})
	return nil
}

func (l *chanListener) Addr() net.Addr {
	return l.addr
}

// WaitUntil polls pred until it returns true or the deadline expires.
func WaitUntil(t testing.TB, timeout time.Duration, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !pred() {
		t.Fatalf("condition not met within %v", timeout)
	}
}

// Suppress unused import lint if context is needed later by callers.
var _ = context.Background
