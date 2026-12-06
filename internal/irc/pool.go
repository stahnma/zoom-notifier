package irc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	stdlog "log"
	"os"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/stahnma/zoom-notifier/internal/store"
	ircevent "github.com/thoj/go-ircevent"
)

// minSendInterval spaces messages on a persistent connection so a burst (for
// example everyone leaving when a meeting ends) doesn't trip server flood
// limits.
const minSendInterval = 500 * time.Millisecond

// errPoolClosed is returned by Send after Close.
var errPoolClosed = errors.New("irc pool is closed")

// Pool sends IRC notifications. Configs with Persistent set share one
// long-lived connection per (tenant, server) that stays joined to the channels
// it has posted to and reconnects on drop; other configs use Relay, which
// connects for each message.
//
// The zoom-notifier deployment runs a single instance, so one connection per
// config is enough; several instances would each open their own.
type Pool struct {
	relay       *Relay
	joinTimeout time.Duration

	mu     sync.Mutex
	conns  map[poolKey]*persistentConn
	closed bool
}

type poolKey struct{ tenantID, server string }

// NewPool returns an empty Pool.
func NewPool() *Pool {
	return &Pool{
		relay:       &Relay{},
		joinTimeout: defaultJoinTimeout,
		conns:       make(map[poolKey]*persistentConn),
	}
}

// Send delivers msg to channel using config.
func (p *Pool) Send(ctx context.Context, config *store.IRCConfig, channel string, msg string) error {
	if !config.Persistent {
		return p.relay.Send(ctx, config, channel, msg)
	}
	if config.Server == "" || config.Nick == "" || channel == "" || msg == "" {
		return errors.New("IRC server, nick, channel, and message are required")
	}
	conn, err := p.conn(config)
	if err != nil {
		return err
	}
	return conn.send(ctx, channel, msg, p.joinTimeout)
}

// conn returns the live connection for config, replacing one built from
// different settings (nick, password, TLS).
func (p *Pool) conn(config *store.IRCConfig) (*persistentConn, error) {
	key := poolKey{config.TenantID, config.Server}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errPoolClosed
	}
	if c, ok := p.conns[key]; ok {
		if c.settings == settingsOf(config) {
			return c, nil
		}
		log.WithFields(log.Fields{"tenant_id": config.TenantID, "server": config.Server}).
			Info("IRC config changed, replacing persistent connection")
		c.close()
		delete(p.conns, key)
	}
	c, err := dialPersistent(config, p.joinTimeout)
	if err != nil {
		return nil, err
	}
	p.conns[key] = c
	return c, nil
}

// Close quits every persistent connection. Later sends fail.
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for key, c := range p.conns {
		c.close()
		delete(p.conns, key)
	}
}

// connSettings are the config fields a connection is built from.
type connSettings struct {
	nick, password      string
	useTLS, insecureTLS bool
}

func settingsOf(c *store.IRCConfig) connSettings {
	return connSettings{c.Nick, c.Password, c.UseTLS, c.InsecureTLS}
}

// persistentConn is one long-lived IRC connection.
type persistentConn struct {
	irc      *ircevent.Connection
	settings connSettings
	server   string

	sendMu   sync.Mutex // serializes sends and spaces them by minSendInterval
	lastSend time.Time

	mu         sync.Mutex
	registered bool
	wanted     map[string]bool // channels to stay in (lowercased)
	joined     map[string]bool // channels currently joined (lowercased)
	changed    chan struct{}   // closed and replaced on any state change
}

func dialPersistent(config *store.IRCConfig, timeout time.Duration) (*persistentConn, error) {
	c := &persistentConn{
		settings: settingsOf(config),
		server:   config.Server,
		wanted:   make(map[string]bool),
		joined:   make(map[string]bool),
		changed:  make(chan struct{}),
	}
	irccon := ircevent.IRC(config.Nick, config.Nick)
	irccon.Timeout = timeout
	if config.UseTLS {
		irccon.UseTLS = true
		irccon.TLSConfig = tlsConfig(config)
	}
	irccon.Password = config.Password
	// go-ircevent has no disconnect callback, and its Connected() races with
	// the reconnect in Loop. Loop does log this line before every reconnect,
	// so watch the log to mark the connection down until the next 001.
	irccon.Log = stdlog.New(disconnectWatcher{c: c, out: os.Stdout}, "", stdlog.LstdFlags)

	// 001 arrives on every (re)registration: rejoin everything we want.
	irccon.AddCallback("001", func(e *ircevent.Event) {
		c.mu.Lock()
		c.registered = true
		c.joined = make(map[string]bool)
		for ch := range c.wanted {
			irccon.Join(ch)
		}
		c.notifyLocked()
		c.mu.Unlock()
	})
	irccon.AddCallback("JOIN", func(e *ircevent.Event) {
		if !strings.EqualFold(e.Nick, irccon.GetNick()) || len(e.Arguments) == 0 {
			return
		}
		c.setJoined(e.Arguments[0], true)
	})
	for _, code := range []string{"PART", "KICK"} {
		irccon.AddCallback(code, func(e *ircevent.Event) {
			// PART: nick is the sender. KICK: second argument is the kicked nick.
			who := e.Nick
			if e.Code == "KICK" && len(e.Arguments) > 1 {
				who = e.Arguments[1]
			}
			if strings.EqualFold(who, irccon.GetNick()) && len(e.Arguments) > 0 {
				c.setJoined(e.Arguments[0], false)
			}
		})
	}

	if err := irccon.Connect(config.Server); err != nil {
		return nil, fmt.Errorf("connect to IRC server %s: %w", config.Server, err)
	}
	c.irc = irccon
	// Loop reconnects on errors until Quit; the 001 callback then rejoins.
	go irccon.Loop()
	log.WithFields(log.Fields{"server": config.Server, "nick": config.Nick}).Info("opened persistent IRC connection")
	return c, nil
}

// markDisconnected records that the connection dropped. Sends wait until the
// reconnect's 001 has re-registered and rejoined.
func (c *persistentConn) markDisconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registered = false
	c.joined = make(map[string]bool)
	c.notifyLocked()
}

// disconnectWatcher is go-ircevent's log output. It forwards every line and
// notices the "Error, disconnected" line Loop writes before reconnecting.
type disconnectWatcher struct {
	c   *persistentConn
	out *os.File
}

func (w disconnectWatcher) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Error, disconnected")) {
		w.c.markDisconnected()
	}
	return w.out.Write(p)
}

func (c *persistentConn) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *persistentConn) setJoined(channel string, joined bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.joined[strings.ToLower(channel)] = joined
	c.notifyLocked()
}

// waitJoined makes sure channel is wanted and joined, waiting up to timeout.
func (c *persistentConn) waitJoined(ctx context.Context, channel string, timeout time.Duration) error {
	key := strings.ToLower(channel)
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	c.mu.Lock()
	if !c.wanted[key] {
		c.wanted[key] = true
		if c.registered {
			c.irc.Join(channel)
		}
	}
	for !c.registered || !c.joined[key] {
		changed := c.changed
		c.mu.Unlock()
		select {
		case <-changed:
		case <-deadline.C:
			return fmt.Errorf("timed out after %s waiting to join %s on %s", timeout, channel, c.server)
		case <-ctx.Done():
			return ctx.Err()
		}
		c.mu.Lock()
	}
	c.mu.Unlock()
	return nil
}

func (c *persistentConn) send(ctx context.Context, channel, msg string, timeout time.Duration) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	if err := c.waitJoined(ctx, channel, timeout); err != nil {
		log.WithError(err).WithFields(log.Fields{"server": c.server, "channel": channel}).Error("persistent IRC send failed")
		return err
	}
	if wait := minSendInterval - time.Since(c.lastSend); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.irc.Privmsg(channel, msg)
	c.lastSend = time.Now()
	log.WithFields(log.Fields{"server": c.server, "channel": channel}).Info("sent IRC message (persistent)")
	return nil
}

// close quits the connection. Quit also stops Loop's reconnect attempts, so
// it is called even while disconnected.
func (c *persistentConn) close() {
	if c.irc != nil {
		c.irc.Quit()
	}
}
