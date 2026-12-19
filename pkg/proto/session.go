package proto

import (
	"encoding/binary"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// Session aggregates multiple Subflows (up to N relay paths) into one virtual multipath link.
type Session struct {
	ID       uint64
	isServer bool

	sfMu     sync.RWMutex
	subflows []*Subflow
	rrCursor atomic.Uint32

	stMu     sync.RWMutex
	streams  map[uint32]*Stream
	nextSID  atomic.Uint32
	acceptCh chan *Stream

	closed    chan struct{}
	closeOnce sync.Once
	lastActTs atomic.Int64
}

func NewSession(id uint64, isServer bool) *Session {
	s := &Session{
		ID:       id,
		isServer: isServer,
		streams:  make(map[uint32]*Stream, 32),
		acceptCh: make(chan *Stream, 64),
		closed:   make(chan struct{}),
	}
	if isServer {
		s.nextSID.Store(2)
	} else {
		s.nextSID.Store(1)
	}
	s.lastActTs.Store(time.Now().Unix())
	go s.maintenanceLoop()
	return s
}

func (s *Session) Close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.sfMu.Lock()
		for _, sf := range s.subflows {
			sf.Close()
		}
		s.subflows = nil
		s.sfMu.Unlock()

		s.stMu.Lock()
		streams := make([]*Stream, 0, len(s.streams))
		for _, st := range s.streams {
			streams = append(streams, st)
		}
		s.streams = nil
		s.stMu.Unlock()
		for _, st := range streams {
			st.onReset()
		}
	})
}

func (s *Session) AddSubflow(sf *Subflow) {
	s.sfMu.Lock()
	// Replace any dead subflow or same ID
	kept := s.subflows[:0]
	for _, old := range s.subflows {
		if old.IsAlive() && old.ID != sf.ID {
			kept = append(kept, old)
		} else if old.ID == sf.ID {
			old.Close()
		}
	}
	s.subflows = append(kept, sf)
	s.sfMu.Unlock()
	s.lastActTs.Store(time.Now().Unix())

	go sf.WriteLoop()
	go s.readLoop(sf)
}

func (s *Session) removeSubflow(sf *Subflow) {
	sf.Close()
	s.sfMu.Lock()
	kept := s.subflows[:0]
	for _, cur := range s.subflows {
		if cur != sf && cur.IsAlive() {
			kept = append(kept, cur)
		}
	}
	s.subflows = kept
	s.sfMu.Unlock()
}

func (s *Session) readLoop(sf *Subflow) {
	defer s.removeSubflow(sf)
	for {
		_ = sf.conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		f, err := sf.cc.ReadFrame()
		if err != nil {
			return
		}
		now := time.Now()
		sf.lastRxTs.Store(now.UnixMilli())
		s.lastActTs.Store(now.Unix())

		switch f.Type {
		case FrameData:
			sf.rxChunks.Add(1)
			sf.rxBytes.Add(uint64(len(f.Payload)))
			if st := s.getStream(f.StreamID); st != nil {
				st.onData(f.Seq, f.Payload, sf)
			} else {
				sf.EnqueueCtrl(&Frame{Type: FrameRst, StreamID: f.StreamID})
			}
		case FrameAck:
			if st := s.getStream(f.StreamID); st != nil {
				st.onAck(f.Seq)
			}
		case FrameWindow:
			if st := s.getStream(f.StreamID); st != nil {
				st.onWindow(f.Extra)
			}
		case FrameOpen:
			target := byte(f.Extra & 0xff)
			addr := string(f.Payload)
			st := newStream(s, f.StreamID, target, addr)
			s.stMu.Lock()
			if _, exists := s.streams[f.StreamID]; !exists && s.streams != nil {
				s.streams[f.StreamID] = st
				s.stMu.Unlock()
				select {
				case s.acceptCh <- st:
				case <-s.closed:
				}
			} else {
				s.stMu.Unlock()
			}
		case FrameFin:
			if st := s.getStream(f.StreamID); st != nil {
				st.onFin(f.Seq)
			}
		case FrameRst:
			if st := s.getStream(f.StreamID); st != nil {
				st.onReset()
			}
		case FramePing:
			sf.EnqueueCtrl(&Frame{Type: FramePong, Payload: f.Payload})
		case FramePong:
			if len(f.Payload) == 8 {
				sentNs := int64(binary.BigEndian.Uint64(f.Payload))
				rtt := time.Duration(now.UnixNano() - sentNs)
				if rtt > 0 && rtt < 5*time.Second {
					sf.UpdateRTT(rtt)
				}
			}
		case FrameHello:
			if len(f.Payload) > 0 {
				sf.Name = string(f.Payload)
			}
			if f.Extra > 0 {
				sf.ID = f.Extra
			}
		}
	}
}

func (s *Session) getStream(id uint32) *Stream {
	s.stMu.RLock()
	st := s.streams[id]
	s.stMu.RUnlock()
	return st
}

func (s *Session) removeStream(id uint32) {
	s.stMu.Lock()
	delete(s.streams, id)
	s.stMu.Unlock()
}

func (s *Session) OpenStream(target byte, targetAddr string) (*Stream, error) {
	id := s.nextSID.Add(2)
	st := newStream(s, id, target, targetAddr)
	s.stMu.Lock()
	if s.streams == nil {
		s.stMu.Unlock()
		return nil, ErrStreamClosed
	}
	s.streams[id] = st
	s.stMu.Unlock()
	openFrame := &Frame{Type: FrameOpen, StreamID: id, Extra: uint32(target), Payload: []byte(targetAddr)}
	// Broadcast FrameOpen on every alive subflow (idempotent on peer) so TCP FIFO
	// guarantees FrameOpen always precedes any FrameData arriving on any subflow.
	s.sfMu.RLock()
	sent := 0
	for _, sf := range s.subflows {
		if sf.IsAlive() && sf.EnqueueCtrl(openFrame) {
			sent++
		}
	}
	s.sfMu.RUnlock()
	if sent == 0 {
		s.removeStream(id)
		return nil, ErrNoSubflow
	}
	return st, nil
}

func (s *Session) AcceptStream() (*Stream, error) {
	select {
	case st := <-s.acceptCh:
		return st, nil
	case <-s.closed:
		return nil, ErrStreamClosed
	}
}

// pickSubflow selects the best subflow for chunk seq.
// seq < SmallFlowThreshold: lowest-RTT healthy subflow (zero reordering latency for web/chat).
// seq >= SmallFlowThreshold: true MPTCP-style weighted striping across ALL healthy subflows!
func (s *Session) pickSubflow(seq uint32) *Subflow {
	s.sfMu.RLock()
	defer s.sfMu.RUnlock()
	if len(s.subflows) == 0 {
		return nil
	}
	nowMs := time.Now().UnixMilli()

	// Fast path for tiny interactive streams: lowest RTT unpenalized subflow
	if seq < SmallFlowThreshold {
		var best *Subflow
		bestScore := math.MaxFloat64
		for _, sf := range s.subflows {
			if !sf.IsAlive() {
				continue
			}
			sc := float64(sf.rttUs.Load())
			if nowMs < sf.penaltyTs.Load() {
				sc += 1_000_000
			}
			if sc < bestScore {
				bestScore = sc
				best = sf
			}
		}
		return best
	}

	// Striped path: balance by utilization ratio (inflight / cwnd) + mild RTT bias + round-robin tie-break
	start := int(s.rrCursor.Add(1)) % len(s.subflows)
	var best *Subflow
	bestScore := math.MaxFloat64
	for i := 0; i < len(s.subflows); i++ {
		sf := s.subflows[(start+i)%len(s.subflows)]
		if !sf.IsAlive() {
			continue
		}
		cwnd := float64(sf.cwnd.Load())
		if cwnd < 1 {
			cwnd = 1
		}
		inf := float64(sf.inflight.Load())
		pen := 0.0
		if nowMs < sf.penaltyTs.Load() {
			pen = 50.0 // strongly avoid throttled or stalled path
		}
		// Load ratio + gentle RTT tie-breaker so all 5 healthy paths get striped evenly
		score := (inf / cwnd) + (float64(sf.rttUs.Load()) / 2_000_000.0) + pen
		if score < bestScore {
			bestScore = score
			best = sf
		}
	}
	return best
}

func (s *Session) pickFallbackSubflow(excludeID uint32) *Subflow {
	s.sfMu.RLock()
	defer s.sfMu.RUnlock()
	nowMs := time.Now().UnixMilli()
	var best, anyAlive *Subflow
	bestScore := math.MaxFloat64
	for _, sf := range s.subflows {
		if !sf.IsAlive() {
			continue
		}
		if anyAlive == nil {
			anyAlive = sf
		}
		if sf.ID == excludeID {
			continue
		}
		sc := float64(sf.inflight.Load())/float64(max(1, sf.cwnd.Load())) + float64(sf.rttUs.Load())/500_000.0
		if nowMs < sf.penaltyTs.Load() {
			sc += 50.0
		}
		if sc < bestScore {
			bestScore = sc
			best = sf
		}
	}
	if best != nil {
		return best
	}
	return anyAlive
}

func (s *Session) sendCtrlAny(f *Frame) bool {
	if sf := s.pickSubflow(0); sf != nil && sf.EnqueueCtrl(f) {
		return true
	}
	s.sfMu.RLock()
	defer s.sfMu.RUnlock()
	for _, sf := range s.subflows {
		if sf.IsAlive() && sf.EnqueueCtrl(f) {
			return true
		}
	}
	return false
}

func (s *Session) maintenanceLoop() {
	rescueTk := time.NewTicker(150 * time.Millisecond)
	pingTk := time.NewTicker(3 * time.Second)
	defer rescueTk.Stop()
	defer pingTk.Stop()
	for {
		select {
		case <-s.closed:
			return
		case now := <-rescueTk.C:
			minRtt := int64(60_000)
			s.sfMu.RLock()
			for _, sf := range s.subflows {
				if sf.IsAlive() && sf.rttUs.Load() < minRtt {
					minRtt = sf.rttUs.Load()
				}
			}
			s.sfMu.RUnlock()
			thresh := time.Duration(minRtt*4) * time.Microsecond
			if thresh < 350*time.Millisecond {
				thresh = 350 * time.Millisecond
			}
			s.stMu.RLock()
			list := make([]*Stream, 0, len(s.streams))
			for _, st := range s.streams {
				list = append(list, st)
			}
			s.stMu.RUnlock()
			for _, st := range list {
				st.rescueStalled(now, thresh)
			}
		case now := <-pingTk.C:
			if !s.isServer {
				var tsBuf [8]byte
				binary.BigEndian.PutUint64(tsBuf[:], uint64(now.UnixNano()))
				s.sfMu.RLock()
				for _, sf := range s.subflows {
					if sf.IsAlive() {
						sf.EnqueueCtrl(&Frame{Type: FramePing, Payload: tsBuf[:]})
					}
				}
				s.sfMu.RUnlock()
			}
		}
	}
}

func (s *Session) SubflowCount() int {
	s.sfMu.RLock()
	defer s.sfMu.RUnlock()
	return len(s.subflows)
}

func (s *Session) LastActivity() int64 { return s.lastActTs.Load() }

func (s *Session) Stats() []SubflowStats {
	s.sfMu.RLock()
	defer s.sfMu.RUnlock()
	out := make([]SubflowStats, 0, len(s.subflows))
	for _, sf := range s.subflows {
		out = append(out, sf.Stats())
	}
	return out
}
