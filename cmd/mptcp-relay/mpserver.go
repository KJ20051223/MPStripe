package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"mpstripe/pkg/proto"
)

type MPServer struct {
	psk      []byte
	cfg      *MPStripeServerConfig
	res      *Resolver
	dialer   *net.Dialer
	mu       sync.Mutex
	sessions map[uint64]*proto.Session
	nextSFID atomic.Uint32
}

func NewMPServer(cfg *MPStripeServerConfig, res *Resolver) *MPServer {
	d := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	d.SetMultipathTCP(false)
	s := &MPServer{
		psk:      []byte(cfg.PSK),
		cfg:      cfg,
		res:      res,
		dialer:   d,
		sessions: make(map[uint64]*proto.Session),
	}
	go s.reapLoop()
	return s
}

func (m *MPServer) reapLoop() {
	tk := time.NewTicker(30 * time.Second)
	defer tk.Stop()
	for range tk.C {
		now := time.Now().Unix()
		m.mu.Lock()
		for id, sess := range m.sessions {
			if sess.SubflowCount() == 0 && now-sess.LastActivity() > 120 {
				sess.Close()
				delete(m.sessions, id)
				log.Printf("[mpstripe] reaped idle session %016x", id)
			}
		}
		m.mu.Unlock()
	}
}

func (m *MPServer) HandleSubflow(sessionID uint64, nonce []byte, r io.Reader, conn net.Conn) {
	cc, err := proto.NewCryptoConn(r, conn, m.psk, nonce, true)
	if err != nil {
		_ = conn.Close()
		return
	}
	m.mu.Lock()
	sess, exists := m.sessions[sessionID]
	if !exists {
		sess = proto.NewSession(sessionID, true)
		m.sessions[sessionID] = sess
		go m.serveSession(sess)
		log.Printf("[mpstripe] new session %016x from %s", sessionID, conn.RemoteAddr())
	}
	m.mu.Unlock()

	sfID := m.nextSFID.Add(1)
	sf := proto.NewSubflow(sfID, conn.RemoteAddr().String(), conn, cc)
	sess.AddSubflow(sf)
}

func (m *MPServer) serveSession(sess *proto.Session) {
	for {
		st, err := sess.AcceptStream()
		if err != nil {
			return
		}
		go m.handleStream(st)
	}
}

var srvBufPool = sync.Pool{
	New: func() any { b := make([]byte, 64*1024); return &b },
}

func isDisallowedDirectAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func (m *MPServer) handleStream(st *proto.Stream) {
	defer st.Close()
	var target string
	var resolved string
	if st.Target == proto.TargetDirect {
		if !m.cfg.AllowDir || st.TargetAddr == "" {
			return
		}
		resolved = m.res.ResolveTCP(st.TargetAddr)
		if isDisallowedDirectAddr(resolved) {
			log.Printf("[mpstripe] blocked private/loopback direct target %s -> %s", st.TargetAddr, resolved)
			return
		}
	} else {
		key := fmt.Sprintf("%d", st.Target)
		target = m.cfg.Targets[key]
		if target == "" {
			return
		}
		resolved = m.res.ResolveTCP(target)
	}
	dst, err := m.dialer.Dial("tcp", resolved)
	if err != nil {
		return
	}
	defer dst.Close()
	if tc, ok := dst.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		bp := srvBufPool.Get().(*[]byte)
		defer srvBufPool.Put(bp)
		_, _ = io.CopyBuffer(dst, st, *bp)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		bp := srvBufPool.Get().(*[]byte)
		defer srvBufPool.Put(bp)
		_, _ = io.CopyBuffer(st, dst, *bp)
		_ = st.CloseWrite()
	}()
	wg.Wait()
}
