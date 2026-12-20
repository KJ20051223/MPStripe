package client

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"mpstripe/pkg/proto"
)

type RelayEndpoint struct {
	Name    string `json:"name"`
	Addr    string `json:"addr"`
	Enabled *bool  `json:"enabled,omitempty"` // nil or true => enabled
}

func (r RelayEndpoint) IsEnabled() bool {
	return r.Enabled == nil || *r.Enabled
}

type ForwardRule struct {
	Name      string `json:"name"`
	Listen    string `json:"listen"`
	Target    byte   `json:"target"` // target exit ID (1-255)
	UDPRemote string `json:"udp_remote,omitempty"`
}

type Config struct {
	PSK          string          `json:"psk"`
	Relays       []RelayEndpoint `json:"relays"`
	Forwards     []ForwardRule   `json:"forwards"`
	Socks5Listen string          `json:"socks5_listen,omitempty"`
	StatusListen string          `json:"status_listen,omitempty"`
}

type Client struct {
	cfg      Config
	psk      []byte
	sess     *proto.Session
	stopCh   chan struct{}
	stopOnce sync.Once
	mu       sync.Mutex
	wakeCh   chan struct{}
	closers  []io.Closer
}

func randomSessionID() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	v := binary.BigEndian.Uint64(b[:])
	if v == 0 {
		v = uint64(time.Now().UnixNano())
	}
	return v
}

func New(cfg Config) (*Client, error) {
	if cfg.PSK == "" || len(cfg.Relays) == 0 {
		return nil, fmt.Errorf("psk and relays are required")
	}
	sid := randomSessionID()
	return &Client{
		cfg:    cfg,
		psk:    []byte(cfg.PSK),
		sess:   proto.NewSession(sid, false),
		stopCh: make(chan struct{}),
		wakeCh: make(chan struct{}),
	}, nil
}

func (c *Client) wakeDialers() {
	c.mu.Lock()
	close(c.wakeCh)
	c.wakeCh = make(chan struct{})
	c.mu.Unlock()
}

func (c *Client) getWakeCh() <-chan struct{} {
	c.mu.Lock()
	ch := c.wakeCh
	c.mu.Unlock()
	return ch
}

func (c *Client) Start() error {
	activeCount := 0
	for i, r := range c.cfg.Relays {
		if !r.IsEnabled() || r.Addr == "" {
			continue
		}
		activeCount++
		go c.maintainSubflow(uint32(i+1), r)
	}
	if activeCount == 0 {
		return fmt.Errorf("no enabled relays")
	}
	for _, fw := range c.cfg.Forwards {
		if err := c.startForward(fw); err != nil {
			c.Stop()
			return err
		}
	}
	if c.cfg.Socks5Listen != "" {
		if err := c.startSocks5(c.cfg.Socks5Listen); err != nil {
			c.Stop()
			return err
		}
	}
	if c.cfg.StatusListen != "" {
		c.startStatusHTTP(c.cfg.StatusListen)
	}
	return nil
}

func (c *Client) Reconnect() {
	if c.sess != nil {
		c.sess.DropAllSubflows()
	}
	c.wakeDialers()
}

func (c *Client) Stop() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
		c.mu.Lock()
		for _, cl := range c.closers {
			_ = cl.Close()
		}
		c.closers = nil
		c.mu.Unlock()
		c.sess.Close()
	})
}

func (c *Client) StatusJSON() []byte {
	out := map[string]any{
		"session_id": fmt.Sprintf("%016x", c.sess.ID),
		"subflows":   c.sess.Stats(),
		"ts":         time.Now().Unix(),
	}
	b, _ := json.Marshal(out)
	return b
}

func (c *Client) addCloser(cl io.Closer) {
	c.mu.Lock()
	c.closers = append(c.closers, cl)
	c.mu.Unlock()
}

func (c *Client) maintainSubflow(id uint32, r RelayEndpoint) {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}
	backoff := 1 * time.Second
	for {
		select {
		case <-c.stopCh:
			return
		default:
		}
		conn, err := dialer.Dial("tcp", r.Addr)
		if err != nil {
			select {
			case <-time.After(backoff):
				if backoff < 5*time.Second {
					backoff += 1 * time.Second
				}
			case <-c.getWakeCh():
				backoff = 1 * time.Second
			case <-c.stopCh:
				return
			}
			continue
		}
		backoff = 1 * time.Second
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		hdr, nonce, err := proto.BuildHandshake(c.psk, c.sess.ID)
		if err != nil {
			_ = conn.Close()
			continue
		}
		if _, err := conn.Write(hdr); err != nil {
			_ = conn.Close()
			continue
		}
		cc, err := proto.NewCryptoConn(conn, conn, c.psk, nonce, false)
		if err != nil {
			_ = conn.Close()
			continue
		}
		sf := proto.NewSubflow(id, r.Name, conn, cc)
		c.sess.AddSubflow(sf)
		sf.EnqueueCtrl(&proto.Frame{Type: proto.FrameHello, Seq: proto.LocalCaps, Extra: id, Payload: []byte(r.Name)})
		log.Printf("[mpstripe] subflow #%d (%s -> %s) connected", id, r.Name, r.Addr)

		// Wait until this subflow dies or client stops
		for sf.IsAlive() {
			select {
			case <-c.stopCh:
				sf.Close()
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
		log.Printf("[mpstripe] subflow #%d (%s) disconnected, reconnecting...", id, r.Name)
		select {
		case <-time.After(800 * time.Millisecond):
		case <-c.getWakeCh():
		case <-c.stopCh:
			return
		}
	}
}

var copyBufPool = sync.Pool{
	New: func() any { b := make([]byte, 64*1024); return &b },
}

func (c *Client) startForward(fw ForwardRule) error {
	ln, err := net.Listen("tcp", fw.Listen)
	if err != nil {
		return err
	}
	c.addCloser(ln)
	log.Printf("[mpstripe] forward %s listening TCP %s -> target#%d", fw.Name, fw.Listen, fw.Target)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(lc net.Conn) {
				defer lc.Close()
				if tc, ok := lc.(*net.TCPConn); ok {
					_ = tc.SetNoDelay(true)
				}
				if c.sess.SubflowCount() == 0 {
					c.wakeDialers()
					for i := 0; i < 20 && c.sess.SubflowCount() == 0; i++ {
						time.Sleep(150 * time.Millisecond)
					}
				}
				st, err := c.sess.OpenStream(fw.Target, "")
				if err != nil {
					return
				}
				defer st.Close()
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					bp := copyBufPool.Get().(*[]byte)
					defer copyBufPool.Put(bp)
					_, _ = io.CopyBuffer(st, lc, *bp)
					_ = st.CloseWrite()
				}()
				go func() {
					defer wg.Done()
					bp := copyBufPool.Get().(*[]byte)
					defer copyBufPool.Put(bp)
					_, _ = io.CopyBuffer(lc, st, *bp)
					if tc, ok := lc.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					}
				}()
				wg.Wait()
			}(conn)
		}
	}()
	if fw.UDPRemote != "" {
		go c.startUDPPass(fw.Listen, fw.UDPRemote)
	}
	return nil
}

func (c *Client) startUDPPass(listen, remote string) {
	la, err := net.ResolveUDPAddr("udp", listen)
	if err != nil {
		return
	}
	pc, err := net.ListenUDP("udp", la)
	if err != nil {
		return
	}
	c.addCloser(pc)
	ra, err := net.ResolveUDPAddr("udp", remote)
	if err != nil {
		return
	}
	var mu sync.Mutex
	peers := make(map[string]*net.UDPConn)
	buf := make([]byte, 65535)
	for {
		n, ca, err := pc.ReadFromUDP(buf)
		if err != nil {
			return
		}
		k := ca.String()
		mu.Lock()
		rc := peers[k]
		if rc == nil {
			if rc, err = net.DialUDP("udp", nil, ra); err == nil {
				peers[k] = rc
				go func(key string, clientAddr *net.UDPAddr, u *net.UDPConn) {
					rb := make([]byte, 65535)
					for {
						_ = u.SetReadDeadline(time.Now().Add(60 * time.Second))
						rn, err := u.Read(rb)
						if err != nil {
							mu.Lock()
							delete(peers, key)
							mu.Unlock()
							_ = u.Close()
							return
						}
						_, _ = pc.WriteToUDP(rb[:rn], clientAddr)
					}
				}(k, ca, rc)
			}
		}
		mu.Unlock()
		if rc != nil {
			_, _ = rc.Write(buf[:n])
		}
	}
}

func (c *Client) startStatusHTTP(listen string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write(c.StatusJSON())
	})
	srv := &http.Server{Addr: listen, Handler: mux}
	c.addCloser(srv)
	go func() { _ = srv.ListenAndServe() }()
}
