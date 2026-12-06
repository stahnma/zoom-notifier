package irc

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/stahnma/zoom-notifier/internal/store"
	ircevent "github.com/thoj/go-ircevent"
)

// defaultJoinTimeout bounds how long Send waits to join the channel.
const defaultJoinTimeout = 10 * time.Second

// Relay sends messages to IRC channels using per-tenant config.
type Relay struct {
	// joinTimeout overrides defaultJoinTimeout; zero uses the default.
	joinTimeout time.Duration
}

// tlsConfig returns the TLS settings for an IRC connection. ServerName is the
// host from config.Server: crypto/tls needs it to verify the certificate and
// refuses to connect without it unless verification is skipped.
func tlsConfig(config *store.IRCConfig) *tls.Config {
	host, _, err := net.SplitHostPort(config.Server)
	if err != nil {
		// No port (or unparseable): treat the whole value as the host.
		host = config.Server
	}
	return &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: config.InsecureTLS, //nolint:gosec // operator opt-in for self-signed certs
	}
}

// Send connects to the IRC server, joins the channel, sends the message, and disconnects.
func (r *Relay) Send(ctx context.Context, config *store.IRCConfig, channel string, msg string) error {
	if config.Server == "" {
		return fmt.Errorf("IRC server is required")
	}
	if config.Nick == "" {
		return fmt.Errorf("IRC nick is required")
	}
	if channel == "" {
		return fmt.Errorf("IRC channel is required")
	}
	if msg == "" {
		return fmt.Errorf("message is required")
	}

	log.WithFields(log.Fields{
		"server":  config.Server,
		"channel": channel,
		"nick":    config.Nick,
		"use_tls": config.UseTLS,
	}).Debug("connecting to IRC server")

	timeout := r.joinTimeout
	if timeout == 0 {
		timeout = defaultJoinTimeout
	}

	irccon := ircevent.IRC(config.Nick, config.Nick)
	// The connection lives for one message. go-ircevent's read deadline is
	// Timeout+PingFreq (about 16 minutes by default), and Loop only returns
	// after a read fails, so a server that accepts but never answers would
	// stall Send, and every notification after it, for that long. Tie both
	// to the join timeout so Send always returns promptly.
	irccon.Timeout = timeout
	irccon.PingFreq = timeout
	if config.UseTLS {
		irccon.UseTLS = true
		irccon.TLSConfig = tlsConfig(config)
	}
	irccon.Password = config.Password

	joined := make(chan struct{}, 1)
	irccon.AddCallback("JOIN", func(e *ircevent.Event) {
		select {
		case joined <- struct{}{}:
		default:
		}
	})

	irccon.AddCallback("001", func(e *ircevent.Event) {
		irccon.Join(channel)
	})

	err := irccon.Connect(config.Server)
	if err != nil {
		log.WithError(err).WithField("server", config.Server).Error("failed to connect to IRC server")
		return fmt.Errorf("connect to IRC server %s: %w", config.Server, err)
	}

	// sendErr reports whether the message was delivered; Loop returns only
	// after Quit, so it is read once Loop is done.
	sendErr := make(chan error, 1)
	go func() {
		select {
		case <-joined:
			irccon.Privmsg(channel, msg)
			log.WithFields(log.Fields{
				"server":  config.Server,
				"channel": channel,
				"nick":    config.Nick,
			}).Info("sent IRC message")
			sendErr <- nil
			time.AfterFunc(1*time.Second, func() {
				irccon.Quit()
			})
		case <-time.After(timeout):
			log.WithFields(log.Fields{
				"server":  config.Server,
				"channel": channel,
			}).Error("timed out waiting to join IRC channel")
			sendErr <- fmt.Errorf("timed out after %s waiting to join %s on %s", timeout, channel, config.Server)
			// Quit marks the connection as stopping; Loop then exits on the
			// next read error, which the short deadlines set above guarantee.
			irccon.Quit()
		}
	}()
	irccon.Loop()

	return <-sendErr
}
