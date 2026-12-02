package h2ping

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy"
)

// relay forwards TCP to the upstream; stall() makes every open connection go
// silent in both directions while staying open, as a stuck path does. New
// connections still pass.
type relay struct {
	ln     net.Listener
	mu     sync.Mutex
	conns  []*atomic.Bool
	closed chan struct{}
}

func newRelay(t *testing.T, upstream string) *relay {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &relay{ln: ln, closed: make(chan struct{})}
	t.Cleanup(func() { close(r.closed); ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			u, err := net.Dial("tcp", upstream)
			if err != nil {
				c.Close()
				continue
			}
			stalled := new(atomic.Bool)
			r.mu.Lock()
			r.conns = append(r.conns, stalled)
			r.mu.Unlock()
			go r.pipe(c, u, stalled)
			go r.pipe(u, c, stalled)
		}
	}()
	return r
}

func (r *relay) pipe(dst, src net.Conn, stalled *atomic.Bool) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if stalled.Load() {
			<-r.closed
			return
		}
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				return
			}
			return
		}
	}
}

func (r *relay) stall() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.conns {
		s.Store(true)
	}
}

func provision(t *testing.T, tr *Transport) http.RoundTripper {
	tr.TLS = &reverseproxy.TLSConfig{InsecureSkipVerify: true}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := tr.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	return tr
}

func get(rt http.RoundTripper, addr string, wait time.Duration) (*http.Response, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	ctx = context.WithValue(ctx, caddy.ReplacerCtxKey, caddy.NewReplacer())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+addr+"/", nil)
	start := time.Now()
	res, err := rt.RoundTrip(req)
	if err == nil {
		_, err = io.ReadAll(res.Body)
		res.Body.Close()
	}
	return res, time.Since(start), err
}

func upstream(t *testing.T) string {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "ok")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

func TestStalledConnectionIsDroppedAndReplaced(t *testing.T) {
	r := newRelay(t, upstream(t))
	rt := provision(t, &Transport{
		PingAfter:   caddy.Duration(500 * time.Millisecond),
		PingTimeout: caddy.Duration(500 * time.Millisecond),
	})
	addr := r.ln.Addr().String()

	res, _, err := get(rt, addr, 5*time.Second)
	if err != nil || res.ProtoMajor != 2 {
		t.Fatalf("warm-up: err=%v proto=%v", err, res)
	}
	r.stall()

	if _, took, err := get(rt, addr, 10*time.Second); err == nil || took > 4*time.Second {
		t.Fatalf("request on the stalled connection: err=%v after %v, want a fast failure", err, took)
	}
	if _, _, err := get(rt, addr, 5*time.Second); err != nil {
		t.Fatalf("the next request should use a fresh connection: %v", err)
	}
}

func TestStockTransportHangsOnAStalledConnection(t *testing.T) {
	r := newRelay(t, upstream(t))
	rt := provision(t, &Transport{})
	rt.(*Transport).HTTPTransport.Transport.HTTP2 = nil
	addr := r.ln.Addr().String()

	if _, _, err := get(rt, addr, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	r.stall()
	if _, took, err := get(rt, addr, 3*time.Second); err == nil || took < 3*time.Second {
		t.Fatalf("without pings the request should hang until its deadline: err=%v after %v", err, took)
	}
}

func TestDefaults(t *testing.T) {
	tr := new(Transport)
	provision(t, tr)
	got := tr.HTTPTransport.Transport.HTTP2
	if got.SendPingTimeout != defaultPingAfter || got.PingTimeout != defaultPingTimeout {
		t.Fatalf("got %+v", got)
	}
}
