package irc

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stahnma/zoom-notifier/internal/store"
)

// fakeIRC is a minimal IRC server: it welcomes after USER, echoes JOINs,
// answers PING, and records connections, joins, and messages.
type fakeIRC struct {
	ln net.Listener

	mu       sync.Mutex
	conns    []net.Conn
	accepted int
	joins    []string
	msgs     []string // "#chan msg"
	errs     []error  // connection errors; never t.Log from server goroutines, which can outlive the test
}

func (f *fakeIRC) recordErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs = append(f.errs, err)
}

func newFakeIRC(t *testing.T) *fakeIRC {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIRC{ln: ln}
	go f.serve()
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Log("close listener:", err)
		}
		f.dropAll()
	})
	return f
}

func (f *fakeIRC) addr() string { return f.ln.Addr().String() }

func (f *fakeIRC) serve() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.accepted++
		f.conns = append(f.conns, conn)
		f.mu.Unlock()
		go f.handle(conn)
	}
}

func (f *fakeIRC) handle(conn net.Conn) {
	nick := "unknown"
	write := func(line string) {
		if _, err := conn.Write([]byte(line + "\r\n")); err != nil {
			f.recordErr(err)
		}
	}
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		line := sc.Text()
		cmd, rest, _ := strings.Cut(line, " ")
		switch cmd {
		case "NICK":
			nick = rest
		case "USER":
			write(":fake 001 " + nick + " :welcome")
		case "PING":
			write(":fake PONG fake " + rest)
		case "JOIN":
			f.mu.Lock()
			f.joins = append(f.joins, rest)
			f.mu.Unlock()
			write(":" + nick + "!u@h JOIN " + rest)
		case "PRIVMSG":
			target, msg, _ := strings.Cut(rest, " :")
			f.mu.Lock()
			f.msgs = append(f.msgs, target+" "+msg)
			f.mu.Unlock()
		case "QUIT":
			if err := conn.Close(); err != nil {
				f.recordErr(err)
			}
			return
		}
	}
}

// dropAll closes every client connection, as a server restart would.
func (f *fakeIRC) dropAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		if err := c.Close(); err != nil {
			f.errs = append(f.errs, err) // already closed by QUIT; expected
		}
	}
	f.conns = nil
}

func (f *fakeIRC) snapshot() (accepted int, joins, msgs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.accepted, append([]string(nil), f.joins...), append([]string(nil), f.msgs...)
}

// waitMsgs waits until n messages have arrived.
func (f *fakeIRC) waitMsgs(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, msgs := f.snapshot(); len(msgs) >= n {
			return msgs
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, _, msgs := f.snapshot()
	t.Fatalf("expected %d messages, got %v", n, msgs)
	return nil
}

func newTestPool(t *testing.T) *Pool {
	t.Helper()
	p := NewPool()
	p.joinTimeout = 2 * time.Second
	p.relay.joinTimeout = 2 * time.Second
	t.Cleanup(p.Close)
	return p
}

func TestPool_PersistentReusesOneConnection(t *testing.T) {
	f := newFakeIRC(t)
	p := newTestPool(t)
	cfg := &store.IRCConfig{TenantID: "T1", Server: f.addr(), Nick: "bot", Persistent: true}

	for _, m := range []string{"one", "two", "three"} {
		if err := p.Send(context.Background(), cfg, "#chan", m); err != nil {
			t.Fatalf("send %q: %v", m, err)
		}
	}
	msgs := f.waitMsgs(t, 3)
	accepted, joins, _ := f.snapshot()
	if accepted != 1 {
		t.Errorf("expected 1 connection, got %d", accepted)
	}
	if len(joins) != 1 {
		t.Errorf("expected 1 JOIN, got %v", joins)
	}
	if strings.Join(msgs, "|") != "#chan one|#chan two|#chan three" {
		t.Errorf("messages out of order or wrong: %v", msgs)
	}
}

func TestPool_PersistentJoinsEachChannelOnce(t *testing.T) {
	f := newFakeIRC(t)
	p := newTestPool(t)
	cfg := &store.IRCConfig{TenantID: "T1", Server: f.addr(), Nick: "bot", Persistent: true}

	for _, ch := range []string{"#a", "#b", "#a"} {
		if err := p.Send(context.Background(), cfg, ch, "hi"); err != nil {
			t.Fatalf("send to %s: %v", ch, err)
		}
	}
	f.waitMsgs(t, 3)
	accepted, joins, _ := f.snapshot()
	if accepted != 1 || len(joins) != 2 {
		t.Errorf("expected 1 connection and 2 joins, got %d connections, joins %v", accepted, joins)
	}
}

func TestPool_NonPersistentConnectsPerMessage(t *testing.T) {
	f := newFakeIRC(t)
	p := newTestPool(t)
	cfg := &store.IRCConfig{TenantID: "T1", Server: f.addr(), Nick: "bot"}

	for _, m := range []string{"one", "two"} {
		if err := p.Send(context.Background(), cfg, "#chan", m); err != nil {
			t.Fatalf("send %q: %v", m, err)
		}
	}
	f.waitMsgs(t, 2)
	if accepted, _, _ := f.snapshot(); accepted != 2 {
		t.Errorf("expected a connection per message (2), got %d", accepted)
	}
}

func TestPool_ConfigChangeReplacesConnection(t *testing.T) {
	f := newFakeIRC(t)
	p := newTestPool(t)
	cfg := &store.IRCConfig{TenantID: "T1", Server: f.addr(), Nick: "bot", Persistent: true}
	if err := p.Send(context.Background(), cfg, "#chan", "one"); err != nil {
		t.Fatal(err)
	}
	changed := *cfg
	changed.Nick = "bot2"
	if err := p.Send(context.Background(), &changed, "#chan", "two"); err != nil {
		t.Fatal(err)
	}
	f.waitMsgs(t, 2)
	if accepted, _, _ := f.snapshot(); accepted != 2 {
		t.Errorf("expected a new connection after config change, got %d connections", accepted)
	}
	p.mu.Lock()
	n := len(p.conns)
	p.mu.Unlock()
	if n != 1 {
		t.Errorf("expected the old connection to be replaced, pool holds %d", n)
	}
}

func TestPool_RecoversAfterServerDrop(t *testing.T) {
	f := newFakeIRC(t)
	p := newTestPool(t)
	cfg := &store.IRCConfig{TenantID: "T1", Server: f.addr(), Nick: "bot", Persistent: true}
	if err := p.Send(context.Background(), cfg, "#chan", "before"); err != nil {
		t.Fatal(err)
	}
	f.waitMsgs(t, 1)

	f.dropAll()

	// The library reconnects; the next send waits for re-registration and rejoin.
	var err error
	for i := 0; i < 20; i++ {
		if err = p.Send(context.Background(), cfg, "#chan", "after"); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("send after drop: %v", err)
	}
	msgs := f.waitMsgs(t, 2)
	if msgs[len(msgs)-1] != "#chan after" {
		t.Errorf("expected message after reconnect, got %v", msgs)
	}
	if _, joins, _ := f.snapshot(); len(joins) < 2 {
		t.Errorf("expected the channel to be rejoined after reconnect, joins %v", joins)
	}
}

func TestPool_SendAfterCloseFails(t *testing.T) {
	f := newFakeIRC(t)
	p := NewPool()
	cfg := &store.IRCConfig{TenantID: "T1", Server: f.addr(), Nick: "bot", Persistent: true}
	p.Close()
	if err := p.Send(context.Background(), cfg, "#chan", "x"); err == nil {
		t.Error("expected an error sending on a closed pool")
	}
}
