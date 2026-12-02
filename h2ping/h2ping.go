// Package h2ping is Caddy's http transport for reverse_proxy that also checks
// HTTP/2 connections to the upstream with PING frames.
//
// Stock Caddy never pings an upstream HTTP/2 connection. When such a connection
// stalls (TCP stays open but nothing arrives), every request multiplexed on it
// hangs, and new requests keep queueing on it, until TCP itself gives up, which
// can take minutes. Go's HTTP/2 client can detect this: after a quiet period it
// sends a PING, and closes the connection if no reply comes in time. Requests
// then fail fast and the next ones open a fresh connection.
package h2ping

import (
	"net/http"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy"
)

const (
	defaultPingAfter   = 5 * time.Second
	defaultPingTimeout = 5 * time.Second
)

func init() {
	caddy.RegisterModule(Transport{})
}

// Transport is reverseproxy.HTTPTransport, configured the same way, plus the
// PING check. In a Caddyfile: `transport h2ping { …the http transport's options… }`.
type Transport struct {
	reverseproxy.HTTPTransport

	// How long a connection may receive nothing before it is pinged. Default 5s.
	PingAfter caddy.Duration `json:"ping_after,omitempty"`
	// How long to wait for the PING reply before closing the connection. Default 5s.
	PingTimeout caddy.Duration `json:"ping_timeout,omitempty"`
}

// CaddyModule returns the Caddy module information.
func (Transport) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.reverse_proxy.transport.h2ping",
		New: func() caddy.Module { return new(Transport) },
	}
}

// Provision builds the stock transport, then turns the PING check on. The
// HTTP/2 client reads these settings for every connection it opens.
func (t *Transport) Provision(ctx caddy.Context) error {
	if err := t.HTTPTransport.Provision(ctx); err != nil {
		return err
	}
	after, timeout := time.Duration(t.PingAfter), time.Duration(t.PingTimeout)
	if after <= 0 {
		after = defaultPingAfter
	}
	if timeout <= 0 {
		timeout = defaultPingTimeout
	}
	t.HTTPTransport.Transport.HTTP2 = &http.HTTP2Config{
		SendPingTimeout: after,
		PingTimeout:     timeout,
	}
	return nil
}

var (
	_ caddy.Provisioner                                = (*Transport)(nil)
	_ http.RoundTripper                                = (*Transport)(nil)
	_ caddy.CleanerUpper                               = (*Transport)(nil)
	_ reverseproxy.TLSTransport                        = (*Transport)(nil)
	_ reverseproxy.H2CTransport                        = (*Transport)(nil)
	_ reverseproxy.HealthCheckSchemeOverriderTransport = (*Transport)(nil)
	_ reverseproxy.ProxyProtocolTransport              = (*Transport)(nil)
)
