package main

import (
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type udpSession struct {
	conn *net.UDPConn
	last atomic.Int64
}

func runUDP(rule Rule, res *Resolver) {
	laddr, err := net.ResolveUDPAddr("udp", rule.Listen)
	if err != nil {
		log.Fatalf("udp resolve %s: %v", rule.Listen, err)
	}
	pc, err := net.ListenUDP("udp", laddr)
	if err != nil {
		log.Fatalf("udp listen %s: %v", rule.Listen, err)
	}
	log.Printf("UDP listening %s -> %s", rule.Listen, rule.Remote)

	var mu sync.RWMutex
	sessions := make(map[string]*udpSession)

	go func() {
		tk := time.NewTicker(30 * time.Second)
		defer tk.Stop()
		for range tk.C {
			now := time.Now().Unix()
			mu.Lock()
			for k, s := range sessions {
				if now-s.last.Load() > 90 {
					_ = s.conn.Close()
					delete(sessions, k)
				}
			}
			mu.Unlock()
		}
	}()

	buf := make([]byte, 65535)
	for {
		n, caddr, err := pc.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		key := caddr.String()
		mu.RLock()
		sess := sessions[key]
		mu.RUnlock()
		if sess == nil {
			raddr, err := net.ResolveUDPAddr("udp", res.ResolveTCP(rule.Remote))
			if err != nil {
				continue
			}
			rc, err := net.DialUDP("udp", nil, raddr)
			if err != nil {
				continue
			}
			sess = &udpSession{conn: rc}
			sess.last.Store(time.Now().Unix())
			mu.Lock()
			sessions[key] = sess
			mu.Unlock()
			go func(k string, ca *net.UDPAddr, s *udpSession) {
				rbuf := make([]byte, 65535)
				for {
					_ = s.conn.SetReadDeadline(time.Now().Add(95 * time.Second))
					rn, err := s.conn.Read(rbuf)
					if err != nil {
						mu.Lock()
						delete(sessions, k)
						mu.Unlock()
						_ = s.conn.Close()
						return
					}
					s.last.Store(time.Now().Unix())
					_, _ = pc.WriteToUDP(rbuf[:rn], ca)
				}
			}(key, caddr, sess)
		}
		sess.last.Store(time.Now().Unix())
		_, _ = sess.conn.Write(buf[:n])
	}
}
