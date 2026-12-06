package irc

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stahnma/zoom-notifier/internal/store"
)

func TestRelay_ValidateConfig_MissingServer(t *testing.T) {
	r := &Relay{}
	cfg := &store.IRCConfig{
		TenantID: "T1",
		Server:   "",
		Nick:     "bot",
		Password: "pass",
	}
	err := r.Send(context.Background(), cfg, "#channel", "test")
	if err == nil {
		t.Error("expected error for missing server")
	}
}

func TestRelay_ValidateConfig_MissingNick(t *testing.T) {
	r := &Relay{}
	cfg := &store.IRCConfig{
		TenantID: "T1",
		Server:   "irc.example.com:6697",
		Nick:     "",
		Password: "pass",
	}
	err := r.Send(context.Background(), cfg, "#channel", "test")
	if err == nil {
		t.Error("expected error for missing nick")
	}
}

func TestRelay_ValidateConfig_MissingChannel(t *testing.T) {
	r := &Relay{}
	cfg := &store.IRCConfig{
		TenantID: "T1",
		Server:   "irc.example.com:6697",
		Nick:     "bot",
		Password: "pass",
	}
	err := r.Send(context.Background(), cfg, "", "test")
	if err == nil {
		t.Error("expected error for missing channel")
	}
}

func TestRelay_ValidateConfig_EmptyMessage(t *testing.T) {
	r := &Relay{}
	cfg := &store.IRCConfig{
		TenantID: "T1",
		Server:   "irc.example.com:6697",
		Nick:     "bot",
		Password: "pass",
	}
	err := r.Send(context.Background(), cfg, "#channel", "")
	if err == nil {
		t.Error("expected error for empty message")
	}
}

// Verified TLS needs the hostname to check the certificate against; without
// ServerName crypto/tls refuses to connect at all.
func TestTLSConfig(t *testing.T) {
	tests := []struct {
		name           string
		server         string
		insecure       bool
		wantServerName string
	}{
		{"host and port", "irc.example.com:6697", false, "irc.example.com"},
		{"host without port", "irc.example.com", false, "irc.example.com"},
		{"ipv6 with port", "[2001:db8::1]:6697", false, "2001:db8::1"},
		{"insecure keeps server name", "irc.example.com:6697", true, "irc.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tlsConfig(&store.IRCConfig{Server: tt.server, InsecureTLS: tt.insecure})
			if cfg.ServerName != tt.wantServerName {
				t.Errorf("ServerName = %q, want %q", cfg.ServerName, tt.wantServerName)
			}
			if cfg.InsecureSkipVerify != tt.insecure {
				t.Errorf("InsecureSkipVerify = %v, want %v", cfg.InsecureSkipVerify, tt.insecure)
			}
		})
	}
}

// A send that never reaches the channel must report failure, not success.
func TestRelay_SendReturnsErrorWhenJoinTimesOut(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := ln.Close(); err != nil {
			t.Log("close listener:", err)
		}
	}()
	// Accept and hold connections open without ever speaking IRC.
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() {
				if err := conn.Close(); err != nil {
					t.Log("close conn:", err)
				}
			}()
		}
	}()

	r := &Relay{joinTimeout: 200 * time.Millisecond}
	cfg := &store.IRCConfig{Server: ln.Addr().String(), Nick: "bot"}
	if err := r.Send(context.Background(), cfg, "#channel", "hello"); err == nil {
		t.Fatal("expected an error when the channel is never joined")
	}
}
