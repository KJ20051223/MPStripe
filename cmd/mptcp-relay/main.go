package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"mpstripe/pkg/proto"
)

type Rule struct {
	Listen string `json:"listen"`
	Remote string `json:"remote"`
}

type MPStripeServerConfig struct {
	PSK      string            `json:"psk"`
	MuxPort  string            `json:"mux_port"` // e.g. ":10000"
	Targets  map[string]string `json:"targets"`  // e.g. "1": "127.0.0.1:8001"
	AllowDir bool              `json:"allow_direct"`
}

type Config struct {
	Rules    []Rule                `json:"rules"`
	MPStripe *MPStripeServerConfig `json:"mpstripe,omitempty"`
}

type Resolver struct {
	mu    sync.RWMutex
	cache map[string]struct {
		addr string
		exp  time.Time
	}
}

func NewResolver() *Resolver {
	return &Resolver{cache: make(map[string]struct {
		addr string
		exp  time.Time
	})}
}

func (r *Resolver) ResolveTCP(target string) string {
	host, port, err := net.SplitHostPort(target)
	if err != nil || net.ParseIP(host) != nil {
		return target
	}
	r.mu.RLock()
	if ent, ok := r.cache[target]; ok && time.Now().Before(ent.exp) {
		r.mu.RUnlock()
		return ent.addr
	}
	r.mu.RUnlock()
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return target
	}
	chosen := ips[0].String()
	for _, ip := range ips {
		if ip.To4() != nil {
			chosen = ip.String()
			break
		}
	}
	resolved := net.JoinHostPort(chosen, port)
	r.mu.Lock()
	r.cache[target] = struct {
		addr string
		exp  time.Time
	}{addr: resolved, exp: time.Now().Add(30 * time.Second)}
	r.mu.Unlock()
	return resolved
}

func relayLegacy(src net.Conn, first []byte, remote string, dialer *net.Dialer, res *Resolver) {
	defer src.Close()
	dst, err := dialer.Dial("tcp", res.ResolveTCP(remote))
	if err != nil {
		return
	}
	defer dst.Close()
	if len(first) > 0 {
		if _, err := dst.Write(first); err != nil {
			return
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(src, dst)
		if tc, ok := src.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}

func runTCP(rule Rule, res *Resolver, mp *MPServer, muxThisPort bool) {
	var lc net.ListenConfig
	lc.SetMultipathTCP(true)
	ln, err := lc.Listen(context.Background(), "tcp", rule.Listen)
	if err != nil {
		log.Fatalf("tcp listen %s failed: %v", rule.Listen, err)
	}
	log.Printf("MPTCP TCP listening %s -> %s (mpstripe_mux=%v)", rule.Listen, rule.Remote, muxThisPort)
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	dialer.SetMultipathTCP(false)

	for {
		c, err := ln.Accept()
		if err != nil {
			continue
		}
		if !muxThisPort || mp == nil {
			go relayLegacy(c, nil, rule.Remote, dialer, res)
			continue
		}
		go func(conn net.Conn) {
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
			}
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			buf := make([]byte, 4096)
			n, err := conn.Read(buf)
			_ = conn.SetReadDeadline(time.Time{})
			if err != nil || n == 0 {
				_ = conn.Close()
				return
			}
			if n >= proto.HandshakeLen {
				if sid, nonce, ok := proto.ParseHandshake(mp.psk, buf[:proto.HandshakeLen]); ok {
					var reader io.Reader = conn
					if n > proto.HandshakeLen {
						reader = io.MultiReader(bytes.NewReader(buf[proto.HandshakeLen:n]), conn)
					}
					mp.HandleSubflow(sid, nonce, reader, conn)
					return
				}
			}
			// Normal SS-2022 / Soft Router MPTCP client: zero-latency legacy forwarding
			relayLegacy(conn, buf[:n], rule.Remote, dialer, res)
		}(c)
	}
}

func main() {
	debug.SetGCPercent(60)
	debug.SetMemoryLimit(64 << 20)
	cfgPath := flag.String("c", "/etc/mptcp-relay/config.json", "config path")
	flag.Parse()
	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		log.Fatalf("read config: %v", err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		log.Fatalf("parse config: %v", err)
	}
	res := NewResolver()
	var mp *MPServer
	if cfg.MPStripe != nil && cfg.MPStripe.PSK != "" {
		mp = NewMPServer(cfg.MPStripe, res)
		log.Printf("[mpstripe] enabled on mux_port=%s targets=%d", cfg.MPStripe.MuxPort, len(cfg.MPStripe.Targets))
	}
	for _, r := range cfg.Rules {
		mux := mp != nil && cfg.MPStripe.MuxPort == r.Listen
		go runTCP(r, res, mp, mux)
		go runUDP(r, res)
	}
	select {}
}
