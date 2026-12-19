package proto

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MinCwnd     int32 = 1
	InitCwnd    int32 = 12
	MaxCwnd     int32 = 48
	SendQDepth        = 128
)

type SubflowStats struct {
	ID         uint32  `json:"id"`
	Name       string  `json:"name"`
	Alive      bool    `json:"alive"`
	RTTMs      float64 `json:"rtt_ms"`
	Inflight   int32   `json:"inflight"`
	Cwnd       int32   `json:"cwnd"`
	TxChunks   uint64  `json:"tx_chunks"`
	RxChunks   uint64  `json:"rx_chunks"`
	TxBytes    uint64  `json:"tx_bytes"`
	RxBytes    uint64  `json:"rx_bytes"`
	Penalized  bool    `json:"penalized"`
}

// Subflow represents one encrypted TCP path between client and exit server.
type Subflow struct {
	ID   uint32
	Name string
	conn net.Conn
	cc   *CryptoConn

	sendCh    chan *Frame
	ctrlCh    chan *Frame
	closeOnce sync.Once
	closed    chan struct{}

	alive     atomic.Bool
	rttUs     atomic.Int64 // EWMA RTT in microseconds
	inflight  atomic.Int32
	cwnd      atomic.Int32
	penaltyTs atomic.Int64 // unix ms until which path is penalized

	txChunks atomic.Uint64
	rxChunks atomic.Uint64
	txBytes  atomic.Uint64
	rxBytes  atomic.Uint64
	lastRxTs atomic.Int64
}

func NewSubflow(id uint32, name string, conn net.Conn, cc *CryptoConn) *Subflow {
	sf := &Subflow{
		ID:     id,
		Name:   name,
		conn:   conn,
		cc:     cc,
		sendCh: make(chan *Frame, SendQDepth),
		ctrlCh: make(chan *Frame, 64),
		closed: make(chan struct{}),
	}
	sf.alive.Store(true)
	sf.rttUs.Store(60_000) // default 60ms until first ping
	sf.cwnd.Store(InitCwnd)
	sf.lastRxTs.Store(time.Now().UnixMilli())
	return sf
}

func (s *Subflow) Close() {
	s.closeOnce.Do(func() {
		s.alive.Store(false)
		close(s.closed)
		_ = s.conn.Close()
	})
}

func (s *Subflow) IsAlive() bool { return s.alive.Load() }

func (s *Subflow) UpdateRTT(rtt time.Duration) {
	us := rtt.Microseconds()
	if us < 1000 {
		us = 1000
	}
	old := s.rttUs.Load()
	s.rttUs.Store((old*3 + us) / 4)
}

func (s *Subflow) OnAck(rtt time.Duration) {
	if rtt > 0 && rtt < 5*time.Second {
		s.UpdateRTT(rtt)
	}
	if cur := s.inflight.Add(-1); cur < 0 {
		s.inflight.Store(0)
	}
	// AIMD growth when unpenalized
	if time.Now().UnixMilli() >= s.penaltyTs.Load() {
		if c := s.cwnd.Load(); c < MaxCwnd {
			s.cwnd.CompareAndSwap(c, c+1)
		}
	}
}

func (s *Subflow) OnStall() {
	c := s.cwnd.Load() / 2
	if c < MinCwnd {
		c = MinCwnd
	}
	s.cwnd.Store(c)
	// Penalize throttled/stalled path for 8s so other 4 paths take over immediately
	s.penaltyTs.Store(time.Now().UnixMilli() + 8000)
}

func (s *Subflow) EnqueueCtrl(f *Frame) bool {
	if !s.alive.Load() {
		return false
	}
	select {
	case s.ctrlCh <- f:
		return true
	case <-s.closed:
		return false
	default:
		return false
	}
}

func (s *Subflow) EnqueueData(f *Frame) bool {
	if !s.alive.Load() {
		return false
	}
	select {
	case s.sendCh <- f:
		s.inflight.Add(1)
		s.txChunks.Add(1)
		s.txBytes.Add(uint64(len(f.Payload)))
		return true
	case <-s.closed:
		return false
	default:
		return false
	}
}

func (s *Subflow) WriteLoop() {
	defer s.Close()
	for {
		// Prioritize control frames (ACK / PING / PONG / OPEN / FIN) ahead of data
		select {
		case <-s.closed:
			return
		case f := <-s.ctrlCh:
			_ = s.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if err := s.cc.WriteFrame(f); err != nil {
				return
			}
			continue
		default:
		}
		select {
		case <-s.closed:
			return
		case f := <-s.ctrlCh:
			_ = s.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if err := s.cc.WriteFrame(f); err != nil {
				return
			}
		case f := <-s.sendCh:
			_ = s.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if err := s.cc.WriteFrame(f); err != nil {
				return
			}
		}
	}
}

func (s *Subflow) Stats() SubflowStats {
	return SubflowStats{
		ID:        s.ID,
		Name:      s.Name,
		Alive:     s.alive.Load(),
		RTTMs:     float64(s.rttUs.Load()) / 1000.0,
		Inflight:  s.inflight.Load(),
		Cwnd:      s.cwnd.Load(),
		TxChunks:  s.txChunks.Load(),
		RxChunks:  s.rxChunks.Load(),
		TxBytes:   s.txBytes.Load(),
		RxBytes:   s.rxBytes.Load(),
		Penalized: time.Now().UnixMilli() < s.penaltyTs.Load(),
	}
}
