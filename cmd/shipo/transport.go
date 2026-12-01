package main

import (
	"context"
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"time"
)

// The API's name points to several servers. When one is slow to answer, a connection to it can
// hang before the request is sent: the CLI then tries again, on the servers in another order. Only
// requests not sent at all are retried, so a POST is never made twice.

func init() {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	base := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           shuffledDial(dialer),
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   5 * time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	http.DefaultTransport = retryTransport{base}
}

// shuffledDial resolves the host and tries its addresses in a random order.
func shuffledDial(d *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return d.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupHost(ctx, host)
		if err != nil || len(ips) < 2 {
			return d.DialContext(ctx, network, addr)
		}
		rand.Shuffle(len(ips), func(i, j int) { ips[i], ips[j] = ips[j], ips[i] })
		var last error
		for _, ip := range ips {
			c, err := d.DialContext(ctx, network, net.JoinHostPort(ip, port))
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
}

type retryTransport struct{ base http.RoundTripper }

func (t retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		wrote := false
		trace := &httptrace.ClientTrace{WroteHeaders: func() { wrote = true }}
		r := req.Clone(httptrace.WithClientTrace(req.Context(), trace))
		if attempt > 0 && req.Body != nil {
			if req.GetBody == nil {
				return nil, errors.New("cannot retry this request")
			}
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			r.Body = body
		}
		resp, err := t.base.RoundTrip(r)
		if err == nil || wrote || attempt == 3 || req.Context().Err() != nil {
			return resp, err
		}
		if tr, ok := t.base.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
		time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
	}
}
