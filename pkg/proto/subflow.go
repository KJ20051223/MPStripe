package proto

import (
	"encoding/binary"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MinCwnd      int32 = 10
	InitCwnd     int32 = 18
	MaxCwnd      int32 = 48
	SendQDepth         = 192
	HiCtrlQDepth       = 256
	AckQDepth          = 768
)

type SubflowStats struct {
	ID        uint32  `json:"id"`
	Name      string  `json:"name"`
	Alive     bool    `json:"alive"`
	RTTMs     float64 `json:"rtt_ms"`
	Inflight  int32   `json:"inflight"`
	Cwnd      int32   `json:"cwnd"`
	TxChunks  uint64  `json:"tx_chunks"`
	RxChunks  uint64  `json:"rx_chunks"`
	TxBytes   uint64  `json:"tx_bytes"`
	RxBytes   uint64  `json:"rx_bytes"`
	RxBps     uint64  `json:"rx_bps"`
	TxBps     uint64  `json:"tx_bps"`
	Penalized bool    `json:"penalized"`
}

// Subflow represents one encrypted TCP path between client and exit server.
type Subflow struct {
	ID   uint32
	Name string
	conn net.Conn
	cc   *CryptoConn

	hiCtrlCh  chan *Frame // OPEN / FIN / RST / WINDOW / PING / PONG / HELLO (never dropped)
	ackCh     chan *Frame // ACK frames (large buffer)
	sendCh    chan *Frame // DATA frames
	closeOnce sync.Once
	closed    chan struct{}

	alive       atomic.Bool
	peerCaps    atomic.Uint32 // peer negotiated capability flags (from FrameHello.Seq)
	rttUs       atomic.Int64  // pure PING/PONG EWMA RTT in microseconds (0 = unmeasured)
	baseRTTUs   atomic.Int64  // baseline minimum RTT for bufferbloat detection
	ackCount    atomic.Uint32
	inflight    atomic.Int32
	cwnd        atomic.Int32
	penaltyTs   atomic.Int64 // unix ms until which path is throttled/penalized
	slowStrikes atomic.Int32 // consecutive slow intervals under heavy load
	rescueHits  atomic.Int32 // recent rescue count in current window

	txChunks     atomic.Uint64
	rxChunks     atomic.Uint64
	txBytes      atomic.Uint64
	rxBytes      atomic.Uint64
	rxBps        atomic.Uint64
	txBps        atomic.Uint64
	prevRxBytes  uint64
	prevTxBytes  uint64
	lastSampleNs int64
	lastRxTs     atomic.Int64
}

func NewSubflow(id uint32, name string, conn net.Conn, cc *CryptoConn) *Subflow {
	now := time.Now()
	sf := &Subflow{
		ID:           id,
		Name:         name,
		conn:         conn,
		cc:           cc,
		hiCtrlCh:     make(chan *Frame, HiCtrlQDepth),
		ackCh:        make(chan *Frame, AckQDepth),
		sendCh:       make(chan *Frame, SendQDepth),
		closed:       make(chan struct{}),
		lastSampleNs: now.UnixNano(),
	}
	sf.alive.Store(true)
	sf.cwnd.Store(InitCwnd)
	sf.lastRxTs.Store(now.UnixMilli())
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	return sf
}

func (s *Subflow) decInflight() {
	for {
		cur := s.inflight.Load()
		if cur <= 0 {
			return
		}
		if s.inflight.CompareAndSwap(cur, cur-1) {
			return
		}
	}
}

func (s *Subflow) Close() {
	s.closeOnce.Do(func() {
		s.alive.Store(false)
		close(s.closed)
		_ = s.conn.Close()
	})
}

func (s *Subflow) IsAlive() bool { return s.alive.Load() }

// EffectiveRTTUs returns measured RTT or a neutral 80ms fallback before first PONG.
func (s *Subflow) EffectiveRTTUs() int64 {
	if v := s.rttUs.Load(); v > 0 {
		return v
	}
	return 80_000
}

// UpdatePingRTT updates pure network RTT exclusively from PING/PONG probes
// and gently shrinks cwnd if RTT inflates (Vegas/BBR-style anti-bufferbloat).
func (s *Subflow) UpdatePingRTT(rtt time.Duration) {
	if rtt <= 0 || rtt > 5*time.Second {
		return
	}
	us := rtt.Microseconds()
	if us < 500 {
		us = 500
	}
	old := s.rttUs.Load()
	var cur int64
	if old == 0 {
		cur = us
	} else {
		cur = (old*3 + us) / 4
	}
	s.rttUs.Store(cur)

	base := s.baseRTTUs.Load()
	if base == 0 || us < base {
		s.baseRTTUs.Store(us)
		base = us
	} else if s.inflight.Load() == 0 && us > base {
		// Slowly adapt baseline upward if real route RTT changed while idle
		s.baseRTTUs.Store((base*15 + us) / 16)
		base = s.baseRTTUs.Load()
	}
	// If queueing delay inflates RTT > 1.8x baseline (+ >45ms), gently pull cwnd back without choking wireless links
	if base > 0 && cur > base*180/100 && cur-base > 45_000 {
		c := s.cwnd.Load() * 4 / 5
		if c < MinCwnd {
			c = MinCwnd
		}
		s.cwnd.Store(c)
	}
}

func (s *Subflow) SendPing() bool {
	return s.EnqueueCtrl(&Frame{Type: FramePing})
}

func (s *Subflow) OnAck() {
	if cur := s.inflight.Add(-1); cur < 0 {
		s.inflight.Store(0)
	}
	if time.Now().UnixMilli() >= s.penaltyTs.Load() {
		base := s.baseRTTUs.Load()
		cur := s.rttUs.Load()
		bloated := base > 0 && cur > base*150/100 && cur-base > 30_000
		if !bloated && s.ackCount.Add(1)%2 == 0 {
			if c := s.cwnd.Load(); c < MaxCwnd {
				s.cwnd.CompareAndSwap(c, c+1)
			}
		}
	}
}

// MarkThrottled penalizes a path confirmed to be throttled under real heavy traffic.
func (s *Subflow) MarkThrottled(duration time.Duration) {
	c := s.cwnd.Load() / 2
	if c < MinCwnd {
		c = MinCwnd
	}
	s.cwnd.Store(c)
	s.penaltyTs.Store(time.Now().UnixMilli() + duration.Milliseconds())
	s.slowStrikes.Store(0)
	s.rescueHits.Store(0)
}

func (s *Subflow) EnqueueCtrl(f *Frame) bool {
	if !s.alive.Load() {
		return false
	}
	if f.Type == FrameAck {
		select {
		case s.ackCh <- f:
			return true
		case <-s.closed:
			return false
		default:
			// Brief backpressure before giving up so burst traffic does not drop ACKs and stall peer cwnd
			select {
			case s.ackCh <- f:
				return true
			case <-s.closed:
				return false
			case <-time.After(20 * time.Millisecond):
				return false
			}
		}
	}
	// Critical control frames (OPEN / FIN / RST / WINDOW / PING / PONG / HELLO):
	// wait briefly instead of silently dropping so flow-control never deadlocks.
	select {
	case s.hiCtrlCh <- f:
		return true
	case <-s.closed:
		return false
	case <-time.After(150 * time.Millisecond):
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

func (s *Subflow) writeOne(f *Frame) error {
	if f.Type == FramePing && len(f.Payload) == 0 {
		var ts [8]byte
		binary.BigEndian.PutUint64(ts[:], uint64(time.Now().UnixNano()))
		f = &Frame{Type: FramePing, Payload: ts[:]}
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(25 * time.Second))
	return s.cc.WriteFrame(f)
}

func (s *Subflow) writeAckCoalesced(first *Frame, ackTimer *time.Timer) error {
	// Fall back to standard single FrameAck if peer has not advertised CapAckBatch
	if (s.peerCaps.Load() & CapAckBatch) == 0 {
		return s.writeOne(first)
	}
	const maxBatch = 8
	var batch [maxBatch]*Frame
	batch[0] = first
	n := 1
	var preempt *Frame

	// Greedily drain already-queued ACKs first (zero wait)
	for n < maxBatch {
		select {
		case next := <-s.ackCh:
			batch[n] = next
			n++
		default:
			goto waitMore
		}
	}
waitMore:
	// Wait up to 4ms to coalesce bursts, but IMMEDIATELY yield if any hiCtrl or data frame arrives
	if n < 4 && len(s.hiCtrlCh) == 0 && len(s.sendCh) == 0 {
		ackTimer.Reset(4 * time.Millisecond)
		for n < 4 {
			select {
			case next := <-s.ackCh:
				batch[n] = next
				n++
			case f := <-s.hiCtrlCh:
				preempt = f
				goto stopTimer
			case f := <-s.sendCh:
				preempt = f
				goto stopTimer
			case <-s.closed:
				if !ackTimer.Stop() {
					select {
					case <-ackTimer.C:
					default:
					}
				}
				return net.ErrClosed
			case <-ackTimer.C:
				goto flush
			}
		}
	stopTimer:
		if !ackTimer.Stop() {
			select {
			case <-ackTimer.C:
			default:
			}
		}
	}
flush:
	var err error
	if n == 1 {
		err = s.writeOne(first)
	} else {
		var buf [maxBatch * 8]byte
		for i := 0; i < n; i++ {
			binary.BigEndian.PutUint32(buf[i*8:i*8+4], batch[i].StreamID)
			binary.BigEndian.PutUint32(buf[i*8+4:i*8+8], batch[i].Seq)
		}
		err = s.writeOne(&Frame{Type: FrameAckBatch, Payload: buf[:n*8]})
	}
	if err != nil {
		return err
	}
	if preempt != nil {
		return s.writeOne(preempt)
	}
	return nil
}

func (s *Subflow) WriteLoop() {
	defer s.Close()
	ackTimer := time.NewTimer(time.Hour)
	if !ackTimer.Stop() {
		select {
		case <-ackTimer.C:
		default:
		}
	}
	defer ackTimer.Stop()
	for {
		// Strict priority: critical ctrl > ACK > data
		select {
		case <-s.closed:
			return
		case f := <-s.hiCtrlCh:
			if err := s.writeOne(f); err != nil {
				return
			}
			continue
		default:
		}
		select {
		case <-s.closed:
			return
		case f := <-s.hiCtrlCh:
			if err := s.writeOne(f); err != nil {
				return
			}
		case f := <-s.ackCh:
			if err := s.writeAckCoalesced(f, ackTimer); err != nil {
				return
			}
		case f := <-s.sendCh:
			if err := s.writeOne(f); err != nil {
				return
			}
		}
	}
}

// SampleRates updates smoothed RX/TX bytes-per-second rates normalized by actual elapsed dt.
func (s *Subflow) SampleRates() (rxBps, txBps uint64) {
	nowNs := time.Now().UnixNano()
	dtNs := nowNs - s.lastSampleNs
	if dtNs < 100_000_000 { // guard against sub-100ms calls
		dtNs = 100_000_000
	}
	s.lastSampleNs = nowNs

	rxNow := s.rxBytes.Load()
	txNow := s.txBytes.Load()
	dRx := rxNow - s.prevRxBytes
	dTx := txNow - s.prevTxBytes
	s.prevRxBytes = rxNow
	s.prevTxBytes = txNow

	instRx := uint64(float64(dRx) * 1e9 / float64(dtNs))
	instTx := uint64(float64(dTx) * 1e9 / float64(dtNs))
	prevRx := s.rxBps.Load()
	prevTx := s.txBps.Load()
	if prevRx == 0 || dtNs > 4_000_000_000 {
		rxBps = instRx
	} else {
		rxBps = (prevRx + instRx) / 2
	}
	if prevTx == 0 || dtNs > 4_000_000_000 {
		txBps = instTx
	} else {
		txBps = (prevTx + instTx) / 2
	}
	s.rxBps.Store(rxBps)
	s.txBps.Store(txBps)
	return rxBps, txBps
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
		RxBps:     s.rxBps.Load(),
		TxBps:     s.txBps.Load(),
		Penalized: time.Now().UnixMilli() < s.penaltyTs.Load(),
	}
}
