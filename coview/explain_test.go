package main

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestExplainDial(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now
	client := http.Client{Timeout: 200 * time.Millisecond}
	_, refused := client.Get("http://" + addr)
	unknown := &net.OpError{Op: "dial", Err: &net.DNSError{Name: "no-such-pc.invalid", IsNotFound: true}}
	timeout := &net.OpError{Op: "dial", Err: timeoutErr{}}

	for _, c := range []struct {
		host string
		err  error
		want string
	}{
		{"127.0.0.1", refused, "没有开着的房间"},
		{"no-such-pc.invalid", unknown, "找不到"},
		{"100.64.0.3", timeout, "Tailscale 都已登录"},
		{"192.168.1.20", timeout, "防火墙"},
		{"x", errors.New("boom"), "连不上房间：boom"},
	} {
		if got := explainDial(c.host, c.err); !strings.Contains(got, c.want) {
			t.Errorf("%s %v: %q, want %q", c.host, c.err, got, c.want)
		}
	}
	if got := explainViewer("Starting RTSP handshake failed: Error 10060 Check your firewall and port forwarding rules for port(s): 48010"); !strings.Contains(got, "防火墙挡住了串流端口") {
		t.Error(got)
	}
	if got := explainViewer("something new"); got != "something new" {
		t.Error(got)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }
