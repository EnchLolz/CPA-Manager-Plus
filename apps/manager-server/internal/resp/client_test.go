package resp

import (
	"bufio"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func newPipeClient(t *testing.T) (*Client, net.Conn) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	client := &Client{
		conn:    clientConn,
		reader:  bufio.NewReader(clientConn),
		timeout: 2 * time.Second,
	}
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})
	return client, serverConn
}

func readRequest(t *testing.T, server net.Conn, want string) {
	t.Helper()
	_ = server.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(server, buf); err != nil {
		t.Fatalf("read server-side command: %v", err)
	}
	if string(buf) != want {
		t.Fatalf("unexpected request: %q want %q", buf, want)
	}
}

func writeResponse(t *testing.T, server net.Conn, response string) {
	t.Helper()
	_ = server.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := server.Write([]byte(response)); err != nil {
		t.Fatalf("write server-side response: %v", err)
	}
}

func TestSubscribeSuccess(t *testing.T) {
	client, server := newPipeClient(t)
	done := make(chan error, 1)
	go func() {
		done <- client.Subscribe("usage")
	}()

	readRequest(t, server, "*2\r\n$9\r\nSUBSCRIBE\r\n$5\r\nusage\r\n")
	writeResponse(t, server, "*3\r\n$9\r\nsubscribe\r\n$5\r\nusage\r\n:1\r\n")

	if err := <-done; err != nil {
		t.Fatalf("Subscribe returned error: %v", err)
	}
	if !client.subscribed {
		t.Fatalf("client should be in subscribed state")
	}
}

func TestSubscribeUnsupportedFallsBack(t *testing.T) {
	client, server := newPipeClient(t)
	done := make(chan error, 1)
	go func() {
		done <- client.Subscribe("usage")
	}()

	readRequest(t, server, "*2\r\n$9\r\nSUBSCRIBE\r\n$5\r\nusage\r\n")
	writeResponse(t, server, "-ERR unknown command 'SUBSCRIBE'\r\n")

	err := <-done
	if !errors.Is(err, ErrUnsupportedSubscribe) {
		t.Fatalf("expected ErrUnsupportedSubscribe, got %v", err)
	}
	if client.subscribed {
		t.Fatalf("client should not be in subscribed state on unsupported")
	}
}

func TestReadMessagePayload(t *testing.T) {
	client, server := newPipeClient(t)
	client.subscribed = true

	done := make(chan struct {
		channel string
		payload string
		err     error
	}, 1)
	go func() {
		ch, payload, err := client.ReadMessage()
		done <- struct {
			channel string
			payload string
			err     error
		}{ch, payload, err}
	}()

	payload := `{"model":"gpt"}`
	writeResponse(t, server, "*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$"+itoa(len(payload))+"\r\n"+payload+"\r\n")

	result := <-done
	if result.err != nil {
		t.Fatalf("ReadMessage error: %v", result.err)
	}
	if result.channel != "usage" {
		t.Fatalf("unexpected channel: %q", result.channel)
	}
	if result.payload != payload {
		t.Fatalf("unexpected payload: %q want %q", result.payload, payload)
	}
}

func TestReadMessageSkipsControlFrames(t *testing.T) {
	client, server := newPipeClient(t)
	client.subscribed = true

	done := make(chan struct {
		payload string
		err     error
	}, 1)
	go func() {
		_, payload, err := client.ReadMessage()
		done <- struct {
			payload string
			err     error
		}{payload, err}
	}()

	writeResponse(t, server, "*3\r\n$9\r\nsubscribe\r\n$5\r\nusage\r\n:1\r\n")
	writeResponse(t, server, "*1\r\n$4\r\npong\r\n")
	writeResponse(t, server, "+PONG\r\n")
	payload := `{"ok":true}`
	writeResponse(t, server, "*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$"+itoa(len(payload))+"\r\n"+payload+"\r\n")

	result := <-done
	if result.err != nil {
		t.Fatalf("ReadMessage error: %v", result.err)
	}
	if result.payload != payload {
		t.Fatalf("unexpected payload: %q", result.payload)
	}
}

func TestReadMessageRequiresSubscription(t *testing.T) {
	client, _ := newPipeClient(t)
	_, _, err := client.ReadMessage()
	if err == nil || !strings.Contains(err.Error(), "not in subscribe mode") {
		t.Fatalf("expected subscribe-mode error, got %v", err)
	}
}

func TestSendSubscribePingWritesCommand(t *testing.T) {
	client, server := newPipeClient(t)
	client.subscribed = true

	done := make(chan error, 1)
	go func() {
		done <- client.SendSubscribePing()
	}()

	readRequest(t, server, "*1\r\n$4\r\nPING\r\n")
	if err := <-done; err != nil {
		t.Fatalf("SendSubscribePing error: %v", err)
	}
}

func TestDoRejectedInSubscribeMode(t *testing.T) {
	client, _ := newPipeClient(t)
	client.subscribed = true
	if _, err := client.Do("PING"); err == nil {
		t.Fatalf("expected error when calling Do in subscribe mode")
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

func TestPopClassifiesDroppedReplyAsUncertainAndErrorFrameAsCertain(t *testing.T) {
	client, server := newPipeClient(t)
	go func() {
		readRequest(t, server, "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n$1\r\n2\r\n")
		_ = server.Close()
	}()
	_, dropErr := client.Pop("usage", "right", 2)
	if !IsUncertainPop(dropErr) {
		t.Fatalf("dropped reply err = %v, want IsUncertainPop=true", dropErr)
	}

	client2, server2 := newPipeClient(t)
	go func() {
		readRequest(t, server2, "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n$1\r\n2\r\n")
		writeResponse(t, server2, "-ERR denied\r\n")
	}()
	_, frameErr := client2.Pop("usage", "right", 2)
	if frameErr == nil || IsUncertainPop(frameErr) {
		t.Fatalf("error frame = %v (uncertain=%v), want non-uncertain ErrorReply", frameErr, IsUncertainPop(frameErr))
	}
}

func TestPopRetainsVerifiedPrefixOnUncertainReply(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
	}{
		{"truncated bulk", "*2\r\n$5\r\nfirst\r\n$6\r\nsec"},
		{"invalid terminator", "*2\r\n$5\r\nfirst\r\n$3\r\nabcXX"},
		{"nested array", "*2\r\n$5\r\nfirst\r\n*1\r\n"},
		{"nested error", "*2\r\n$5\r\nfirst\r\n-ERR invalid\r\n"},
		{"huge advertised bulk", "*2\r\n$5\r\nfirst\r\n$9223372036854775807\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := newPipeClient(t)
			go func() {
				readRequest(t, server, "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n$1\r\n2\r\n")
				writeResponse(t, server, tc.reply)
				_ = server.Close()
			}()
			items, err := client.Pop("usage", "right", 2)
			if !IsUncertainPop(err) || len(items) != 1 || items[0] != "first" {
				t.Fatalf("items=%#v err=%v, want verified prefix and uncertainty", items, err)
			}
		})
	}
}

func TestPopCompleteAndRefusedReplies(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		want        int
		refused     bool
	}{
		{"complete", "*2\r\n$5\r\nfirst\r\n$6\r\nsecond\r\n", 2, false},
		{"empty", "*0\r\n", 0, false},
		{"null", "$-1\r\n", 0, false},
		{"refused", "-ERR denied\r\n", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := newPipeClient(t)
			go func() {
				readRequest(t, server, "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n$1\r\n2\r\n")
				writeResponse(t, server, tc.reply)
				_ = server.Close()
			}()
			items, err := client.Pop("usage", "right", 2)
			if len(items) != tc.want || (err != nil) != tc.refused || IsUncertainPop(err) {
				t.Fatalf("items=%#v err=%v, want count=%d refused=%v", items, err, tc.want, tc.refused)
			}
		})
	}
}

func TestPopAndGenericReadEnforceByteAndArrayBudgets(t *testing.T) {
	t.Run("pop_entry_over_budget_preserves_prefix", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.MaxEntryBytes = 8
		client.MaxResponseBytes = 64
		go func() {
			readRequest(t, server, "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n$1\r\n2\r\n")
			writeResponse(t, server, "*2\r\n$5\r\nfirst\r\n$12\r\n0123456789ab\r\n")
			_ = server.Close()
		}()
		items, err := client.Pop("usage", "right", 2)
		if !IsUncertainPop(err) || len(items) != 1 || items[0] != "first" {
			t.Fatalf("items=%#v err=%v, want verified prefix and ErrUncertainPop", items, err)
		}
	})
	t.Run("pop_cumulative_over_budget_preserves_prefix", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.MaxEntryBytes = 16
		client.MaxResponseBytes = 8
		go func() {
			readRequest(t, server, "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n$1\r\n2\r\n")
			writeResponse(t, server, "*2\r\n$5\r\nfirst\r\n$6\r\nsecond\r\n")
			_ = server.Close()
		}()
		items, err := client.Pop("usage", "right", 2)
		if !IsUncertainPop(err) || len(items) != 1 || items[0] != "first" {
			t.Fatalf("items=%#v err=%v, want verified prefix and ErrUncertainPop", items, err)
		}
	})
	t.Run("generic_bulk_and_array_budget_rejects_oversized", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.MaxEntryBytes = 8
		client.MaxArrayElements = 2
		go func() {
			writeResponse(t, server, "*3\r\n$1\r\na\r\n$1\r\nb\r\n$1\r\nc\r\n")
			_ = server.Close()
		}()
		if _, err := client.readValue(); err == nil {
			t.Fatal("expected oversized array error")
		}
	})
	t.Run("pop_non_positive_count_clamped_to_one", func(t *testing.T) {
		client, server := newPipeClient(t)
		go func() {
			readRequest(t, server, "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n$1\r\n1\r\n")
			writeResponse(t, server, "*2\r\n$5\r\nfirst\r\n$6\r\nsecond\r\n")
			_ = server.Close()
		}()
		items, err := client.Pop("usage", "right", 0)
		if !IsUncertainPop(err) || len(items) != 1 || items[0] != "first" {
			t.Fatalf("items=%#v err=%v, want verified prefix of 1 and ErrUncertainPop", items, err)
		}
	})
	t.Run("generic_array_cumulative_byte_budget_rejects_oversized", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.MaxEntryBytes = 8
		client.MaxResponseBytes = 10
		go func() {
			writeResponse(t, server, "*2\r\n$6\r\n123456\r\n$6\r\nabcdef\r\n")
			_ = server.Close()
		}()
		if _, err := client.readValue(); err == nil {
			t.Fatal("expected cumulative byte budget error")
		}
	})
	t.Run("generic_nested_array_depth_budget_rejects_deep_nesting", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.MaxArrayDepth = 2
		go func() {
			writeResponse(t, server, "*1\r\n*1\r\n*1\r\n$1\r\na\r\n")
			_ = server.Close()
		}()
		if _, err := client.readValue(); err == nil {
			t.Fatal("expected array nesting depth budget error")
		}
	})
}

func TestGenericFrameDecoderChargesWireBytesAndCumulativeNestedElements(t *testing.T) {
	t.Run("tiny_budget_rejects_3079_byte_null_and_empty_string_arrays", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			elem string
		}{
			{"resp3_nulls", "_\r\n"},
			{"empty_simple_strings", "+\r\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				payload := "*1024\r\n" + strings.Repeat(tc.elem, 1024)
				if len(payload) != 3079 {
					t.Fatalf("wire payload length = %d, want 3079", len(payload))
				}
				client, server := newPipeClient(t)
				client.MaxResponseBytes = 10
				go func() {
					_, _ = server.Write([]byte(payload))
					_ = server.Close()
				}()
				if _, err := client.readValue(); err == nil {
					t.Fatal("expected byte budget error on 3079-byte frame with MaxResponseBytes=10")
				}
				if !client.Poisoned() {
					t.Fatal("expected client to be poisoned after byte budget error")
				}
			})
		}
	})

	t.Run("exact_wire_framing_byte_accounting", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			frame string
		}{
			{"resp3_null", "_\r\n"},
			{"empty_simple_string", "+\r\n"},
			{"bulk_string", "$2\r\nhi\r\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				exactClient, exactServer := newPipeClient(t)
				exactClient.MaxResponseBytes = int64(len(tc.frame))
				go func() {
					writeResponse(t, exactServer, tc.frame)
				}()
				if _, err := exactClient.readValue(); err != nil {
					t.Fatalf("exact budget %d rejected frame %q: %v", len(tc.frame), tc.frame, err)
				}

				shortClient, shortServer := newPipeClient(t)
				shortClient.MaxResponseBytes = int64(len(tc.frame) - 1)
				go func() {
					_, _ = shortServer.Write([]byte(tc.frame))
					_ = shortServer.Close()
				}()
				if _, err := shortClient.readValue(); err == nil {
					t.Fatalf("budget %d accepted %d-byte frame %q", len(tc.frame)-1, len(tc.frame), tc.frame)
				}
			})
		}
	})

	t.Run("negative_bulk_and_array_lengths_below_minus_one_rejected", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			frame   string
			wantErr bool
		}{
			{"null_bulk", "$-1\r\n", false},
			{"negative_bulk", "$-2\r\n", true},
			{"null_array", "*-1\r\n", false},
			{"negative_array", "*-2\r\n", true},
			{"malformed_null", "_extra\r\n", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client, server := newPipeClient(t)
				go func() {
					_, _ = server.Write([]byte(tc.frame))
					_ = server.Close()
				}()
				val, err := client.readValue()
				if tc.wantErr {
					if err == nil {
						t.Fatalf("expected error for %q, got val=%#v", tc.frame, val)
					}
					if !client.Poisoned() {
						t.Fatalf("expected poisoned client for malformed frame %q", tc.frame)
					}
					return
				}
				if err != nil || val != nil {
					t.Fatalf("frame %q: val=%#v err=%v, want nil/nil", tc.frame, val, err)
				}
			})
		}
	})

	t.Run("cumulative_nested_array_element_budget_prevents_amplification", func(t *testing.T) {
		for _, elem := range []string{"_\r\n", "+\r\n"} {
			inner := "*4\r\n" + strings.Repeat(elem, 4)
			nested := "*4\r\n" + strings.Repeat(inner, 4) // 4 outer + 16 inner = 20 elements
			client, server := newPipeClient(t)
			client.MaxArrayElements = 8
			client.MaxArrayDepth = 4
			client.MaxResponseBytes = 1024 * 1024
			go func() {
				_, _ = server.Write([]byte(nested))
				_ = server.Close()
			}()
			if _, err := client.readValue(); err == nil || !strings.Contains(err.Error(), "element budget") {
				t.Fatalf("elem=%q: err = %v, want cumulative element budget error", elem, err)
			}
			if !client.Poisoned() {
				t.Fatalf("elem=%q: expected client to be poisoned after element budget error", elem)
			}
		}
	})
}

func TestClientIdleTimeoutReusableVsMidFrameAndProtocolErrorPoisoning(t *testing.T) {
	t.Run("zero_byte_idle_timeout_keeps_connection_reusable", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.subscribed = true
		if err := client.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		_, _, err := client.ReadMessage()
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("0-byte idle timeout err = %v, want net.Error timeout", err)
		}
		if client.Poisoned() || IsStreamPoisoned(err) {
			t.Fatalf("0-byte idle timeout must not poison client: poisoned=%v err=%v", client.Poisoned(), err)
		}

		if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		payload := `{"model":"after-idle"}`
		go func() {
			writeResponse(t, server, "*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$"+itoa(len(payload))+"\r\n"+payload+"\r\n")
		}()
		ch, got, err := client.ReadMessage()
		if err != nil || ch != "usage" || got != payload {
			t.Fatalf("subsequent ReadMessage after idle timeout: ch=%q payload=%q err=%v", ch, got, err)
		}
	})

	t.Run("mid_frame_timeout_poisons_connection_and_blocks_reuse", func(t *testing.T) {
		for _, partial := range []string{"*", "*3\r\n$7\r\nmes"} {
			t.Run(partial, func(t *testing.T) {
				client, server := newPipeClient(t)
				client.subscribed = true
				go func() {
					_, _ = server.Write([]byte(partial))
				}()
				if err := client.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
					t.Fatal(err)
				}
				_, _, err := client.ReadMessage()
				if !IsStreamPoisoned(err) || !client.Poisoned() {
					t.Fatalf("partial=%q: err=%v poisoned=%v, want poisoned stream error", partial, err, client.Poisoned())
				}
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					t.Fatalf("partial=%q: mid-frame timeout must not look like an idle net.Error timeout: %v", partial, err)
				}
				if _, _, reuseErr := client.ReadMessage(); !IsStreamPoisoned(reuseErr) {
					t.Fatalf("subsequent ReadMessage err = %v, want ErrStreamPoisoned", reuseErr)
				}
				if pingErr := client.SendSubscribePing(); !IsStreamPoisoned(pingErr) {
					t.Fatalf("subsequent SendSubscribePing err = %v, want ErrStreamPoisoned", pingErr)
				}
			})
		}
	})

	t.Run("budget_and_depth_errors_poison_subsequent_reads", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			setup func(*Client)
			wire  string
		}{
			{
				name:  "byte_budget",
				setup: func(c *Client) { c.MaxResponseBytes = 4 },
				wire:  "+hello\r\n+later\r\n",
			},
			{
				name:  "depth_budget",
				setup: func(c *Client) { c.MaxArrayDepth = 1 },
				wire:  "*1\r\n*1\r\n$1\r\na\r\n+later\r\n",
			},
			{
				name:  "nested_error_frame",
				setup: func(*Client) {},
				wire:  "*2\r\n-ERR boom\r\n$1\r\na\r\n+later\r\n",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client, server := newPipeClient(t)
				tc.setup(client)
				go func() {
					_, _ = server.Write([]byte(tc.wire))
					_ = server.Close()
				}()
				if _, err := client.readValue(); !IsStreamPoisoned(err) || !client.Poisoned() {
					t.Fatalf("first readValue err=%v poisoned=%v, want ErrStreamPoisoned", err, client.Poisoned())
				}
				if _, err := client.readValue(); !IsStreamPoisoned(err) {
					t.Fatalf("second readValue err=%v, want ErrStreamPoisoned", err)
				}
				if _, err := client.Do("PING"); !IsStreamPoisoned(err) {
					t.Fatalf("subsequent Do err=%v, want ErrStreamPoisoned", err)
				}
			})
		}
	})
}

func TestClientIdleCloseAtFrameBoundaryVsMidFrameAndBufferedState(t *testing.T) {
	t.Run("zero_byte_idle_close_stays_unpoisoned_at_frame_boundary", func(t *testing.T) {
		client, _ := newPipeClient(t)
		client.subscribed = true
		go func() {
			time.Sleep(15 * time.Millisecond)
			_ = client.Close()
		}()
		_, _, _, err := client.ReadMessageOrPong()
		if !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("idle close err = %v, want net.ErrClosed or io.ErrClosedPipe", err)
		}
		if client.Poisoned() || IsStreamPoisoned(err) {
			t.Fatalf("idle close poisoned stream: poisoned=%v err=%v", client.Poisoned(), err)
		}
		if !client.AtIdleBoundary() {
			t.Fatal("idle close AtIdleBoundary() = false, want true")
		}
	})

	t.Run("mid_frame_close_poisons_stream_and_clears_idle_boundary", func(t *testing.T) {
		for _, partial := range []string{"*", "*3\r\n$7\r\nme"} {
			t.Run(partial, func(t *testing.T) {
				client, server := newPipeClient(t)
				client.subscribed = true
				wrote := make(chan struct{})
				go func() {
					_, _ = server.Write([]byte(partial))
					close(wrote)
				}()
				go func() {
					<-wrote
					time.Sleep(15 * time.Millisecond)
					_ = client.Close()
				}()
				_, _, _, err := client.ReadMessageOrPong()
				if !client.Poisoned() || !IsStreamPoisoned(err) {
					t.Fatalf("partial=%q: err=%v poisoned=%v, want poisoned stream error", partial, err, client.Poisoned())
				}
				if errors.Is(err, net.ErrClosed) {
					t.Fatalf("partial=%q: mid-frame close must not match raw net.ErrClosed: %v", partial, err)
				}
				if client.AtIdleBoundary() {
					t.Fatalf("partial=%q: AtIdleBoundary() = true after mid-frame close, want false", partial)
				}
			})
		}
	})

	t.Run("unread_buffered_frame_reports_not_at_idle_boundary", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.subscribed = true
		twoFrames := "*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$1\r\na\r\n" +
			"*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$1\r\nb\r\n"
		go func() {
			_, _ = server.Write([]byte(twoFrames))
		}()
		ch, payload, isPong, err := client.ReadMessageOrPong()
		if err != nil || isPong || ch != "usage" || payload != "a" {
			t.Fatalf("first ReadMessageOrPong = (%q, %q, %v, %v), want (usage, a, false, nil)", ch, payload, isPong, err)
		}
		if client.AtIdleBoundary() {
			t.Fatal("AtIdleBoundary() = true while second frame is still buffered, want false")
		}
		ch, payload, isPong, err = client.ReadMessageOrPong()
		if err != nil || isPong || ch != "usage" || payload != "b" {
			t.Fatalf("second ReadMessageOrPong = (%q, %q, %v, %v), want (usage, b, false, nil)", ch, payload, isPong, err)
		}
		if !client.AtIdleBoundary() {
			t.Fatal("AtIdleBoundary() = false after draining buffered frame, want true")
		}
	})

	t.Run("pubsub_pong_array_and_interleaved_message", func(t *testing.T) {
		client, server := newPipeClient(t)
		client.subscribed = true
		go func() {
			_, _ = server.Write([]byte("*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$4\r\nlive\r\n*2\r\n$4\r\npong\r\n$0\r\n\r\n"))
		}()
		ch, payload, isPong, err := client.ReadMessageOrPong()
		if err != nil || isPong || ch != "usage" || payload != "live" {
			t.Fatalf("interleaved message = (%q, %q, %v, %v), want (usage, live, false, nil)", ch, payload, isPong, err)
		}
		_, _, isPong, err = client.ReadMessageOrPong()
		if err != nil || !isPong {
			t.Fatalf("pubsub pong array = (isPong=%v, err=%v), want (true, nil)", isPong, err)
		}
	})
}

func TestAuthFailsClosedOnNonOKReply(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response string
		ok       bool
	}{
		{"ok", "+OK\r\n", true},
		{"lowercase ok", "+ok\r\n", true},
		{"generic string", "+PONG\r\n", false},
		{"integer", ":1\r\n", false},
		{"null", "$-1\r\n", false},
		{"array", "*0\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := newPipeClient(t)
			done := make(chan error, 1)
			go func() {
				done <- client.Auth("secret")
			}()
			readRequest(t, server, "*2\r\n$4\r\nAUTH\r\n$6\r\nsecret\r\n")
			writeResponse(t, server, tc.response)
			err := <-done
			if tc.ok && err != nil {
				t.Fatalf("Auth(%s) returned error: %v", tc.response, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("Auth(%s) accepted non-OK reply", tc.response)
			}
		})
	}
}
