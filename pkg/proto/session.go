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

	stMu          sync.RWMutex
	streams       map[uint32]*Stream
	closedStreams map[uint32]int64 // prevents late broadcast FrameOpen from resurrecting short streams
	nextSID       atomic.Uint32
	acceptCh      chan *Stream
	slotCh   chan struct{}

	closed    chan struct{}
	closeOnce sync.Once
	lastActTs atomic.Int64
}

func NewSession(id uint64, isServer bool) *Session {
	s := &Session{
		ID:            id,
		isServer:      isServer,
		streams:       make(map[uint32]*Stream, 32),
		closedStreams: make(map[uint32]int64, 64),
		acceptCh:      make(chan *Stream, 256),
		slotCh:        make(chan struct{}, 1),
		closed:        make(chan struct{}),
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
	if s.isServer {
		sf.EnqueueCtrl(&Frame{Type: FrameHello, Seq: LocalCaps})
	}
	sf.SendPing()
	s.notifySlot()
}

func (s *Session) notifySlot() {
	select {
	case s.slotCh <- struct{}{}:
	default:
	}
}

func (s *Session) applyHello(cur *Subflow, id uint32, name string, caps uint32) {
	cur.peerCaps.Store(caps)
	s.sfMu.Lock()
	if name != "" {
		cur.Name = name
	}
	if id > 0 {
		cur.ID = id
		kept := s.subflows[:0]
		for _, sf := range s.subflows {
			if sf == cur {
				kept = append(kept, sf)
			} else if sf.ID == cur.ID {
				sf.Close()
			} else if sf.IsAlive() {
				kept = append(kept, sf)
			}
		}
		s.subflows = kept
	}
	s.sfMu.Unlock()
}

// DropAllSubflows closes all current TCP subflows so maintainSubflow redials immediately (e.g. on Wi-Fi/5G switch).
func (s *Session) DropAllSubflows() {
	s.sfMu.Lock()
	list := make([]*Subflow, len(s.subflows))
	copy(list, s.subflows)
	s.sfMu.Unlock()
	for _, sf := range list {
		sf.Close()
	}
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
	s.notifySlot()
}

func (s *Session) readLoop(sf *Subflow) {
	defer s.removeSubflow(sf)
	for {
		_ = sf.conn.SetReadDeadline(time.Now().Add(55 * time.Second))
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
		case FrameAckBatch:
			for off := 0; off+8 <= len(f.Payload); off += 8 {
				sid := binary.BigEndian.Uint32(f.Payload[off : off+4])
				seq := binary.BigEndian.Uint32(f.Payload[off+4 : off+8])
				if st := s.getStream(sid); st != nil {
					st.onAck(seq)
				}
			}
		case FrameWindow:
			if st := s.getStream(f.StreamID); st != nil {
				st.onWindow(f.Extra)
			}
		case FrameOpen:
			target := byte(f.Extra & 0xff)
			addr := string(f.Payload)
			s.stMu.Lock()
			if s.streams == nil {
				s.stMu.Unlock()
				break
			}
			if _, exists := s.streams[f.StreamID]; exists {
				s.stMu.Unlock()
				break
			}
			if _, recentlyClosed := s.closedStreams[f.StreamID]; recentlyClosed {
				s.stMu.Unlock()
				break // ignore late duplicate FrameOpen from slow subflow
			}
			st := newStream(s, f.StreamID, target, addr)
			s.streams[f.StreamID] = st
			s.stMu.Unlock()
			// Non-blocking enqueue so readLoop NEVER stalls reading ACKs/PONGs on burst traffic
			select {
			case s.acceptCh <- st:
			case <-s.closed:
			default:
				s.removeStream(f.StreamID)
				sf.EnqueueCtrl(&Frame{Type: FrameRst, StreamID: f.StreamID})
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
				sf.UpdatePingRTT(rtt)
			}
		case FrameHello:
			s.applyHello(sf, f.Extra, string(f.Payload), f.Seq)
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
	now := time.Now().Unix()
	s.stMu.Lock()
	delete(s.streams, id)
	if s.closedStreams != nil {
		s.closedStreams[id] = now
		if len(s.closedStreams) > 2048 {
			for k, ts := range s.closedStreams {
				if now-ts > 60 {
					delete(s.closedStreams, k)
				}
			}
			if len(s.closedStreams) > 4096 {
				s.closedStreams = make(map[uint32]int64, 64)
			}
		}
	}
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
	// On active demand, if no subflow heard from peer in >6s (e.g. silent Wi-Fi/5G switch),
	// probe immediately and drop dead links within 2s instead of waiting 25s.
	go s.fastProbeIfStale()
	return st, nil
}

func (s *Session) fastProbeIfStale() {
	nowMs := time.Now().UnixMilli()
	s.sfMu.RLock()
	var latestRx int64
	for _, sf := range s.subflows {
		if sf.IsAlive() {
			if t := sf.lastRxTs.Load(); t > latestRx {
				latestRx = t
			}
		}
	}
	if latestRx == 0 || nowMs-latestRx < 6_000 {
		s.sfMu.RUnlock()
		return
	}
	for _, sf := range s.subflows {
		if sf.IsAlive() {
			sf.SendPing()
		}
	}
	s.sfMu.RUnlock()

	time.Sleep(2 * time.Second)
	s.sfMu.RLock()
	var stale []*Subflow
	for _, sf := range s.subflows {
		if sf.IsAlive() && sf.lastRxTs.Load() <= latestRx {
			stale = append(stale, sf)
		}
	}
	s.sfMu.RUnlock()
	for _, sf := range stale {
		sf.Close()
	}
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
			sc := float64(sf.EffectiveRTTUs())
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

	// Striped path: round-robin across idle healthy paths, then balance by inflight/cwnd
	start := int(s.rrCursor.Add(1)) % len(s.subflows)
	var best *Subflow
	bestScore := math.MaxFloat64
	for i := 0; i < len(s.subflows); i++ {
		sf := s.subflows[(start+i)%len(s.subflows)]
		if !sf.IsAlive() {
			continue
		}
		inf := sf.inflight.Load()
		penalized := nowMs < sf.penaltyTs.Load()
		if !penalized && inf == 0 {
			return sf
		}
		cwnd := float64(max(1, sf.cwnd.Load()))
		pen := 0.0
		if penalized {
			pen = 50.0
		}
		score := (float64(inf) / cwnd) + (float64(sf.EffectiveRTTUs()) / 10_000_000.0) + pen
		if score < bestScore {
			bestScore = score
			best = sf
		}
	}
	return best
}

// pickSubflowWithBudget enforces inflight < cwnd per subflow to eliminate TCP-over-TCP bufferbloat.
// Returns (sf, anyAlive): if sf == nil && anyAlive == true, all subflows are at cwnd budget -> wait on slotCh.
func (s *Session) pickSubflowWithBudget(seq uint32) (*Subflow, bool) {
	if seq < SmallFlowThreshold {
		sf := s.pickSubflow(seq)
		return sf, sf != nil
	}
	s.sfMu.RLock()
	defer s.sfMu.RUnlock()
	if len(s.subflows) == 0 {
		return nil, false
	}
	nowMs := time.Now().UnixMilli()
	start := int(s.rrCursor.Add(1)) % len(s.subflows)
	var best *Subflow
	bestScore := math.MaxFloat64
	anyAlive := false
	for i := 0; i < len(s.subflows); i++ {
		sf := s.subflows[(start+i)%len(s.subflows)]
		if !sf.IsAlive() {
			continue
		}
		anyAlive = true
		inf := sf.inflight.Load()
		cwnd := max(int32(1), sf.cwnd.Load())
		if inf >= cwnd {
			continue // strictly respect subflow congestion window to prevent bufferbloat
		}
		penalized := nowMs < sf.penaltyTs.Load()
		if !penalized && inf == 0 {
			return sf, true
		}
		pen := 0.0
		if penalized {
			pen = 50.0
		}
		score := (float64(inf) / float64(cwnd)) + (float64(sf.EffectiveRTTUs()) / 10_000_000.0) + pen
		if score < bestScore {
			bestScore = score
			best = sf
		}
	}
	return best, anyAlive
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
		sc := float64(sf.inflight.Load())/float64(max(1, sf.cwnd.Load())) + float64(sf.EffectiveRTTUs())/1_000_000.0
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
	// Adaptive timer: 1s tick while idle (near-zero CPU wakeups), 250ms tick only while streams are active.
	fastMode := false
	tk := time.NewTicker(1 * time.Second)
	defer tk.Stop()
	var lastRateMs int64
	var lastPingMs int64
	for {
		select {
		case <-s.closed:
			return
		case now := <-tk.C:
			s.stMu.RLock()
			streamCnt := len(s.streams)
			var list []*Stream
			if streamCnt > 0 {
				list = make([]*Stream, 0, streamCnt)
				for _, st := range s.streams {
					list = append(list, st)
				}
			}
			s.stMu.RUnlock()

			if streamCnt > 0 && !fastMode {
				tk.Reset(250 * time.Millisecond)
				fastMode = true
			} else if streamCnt == 0 && fastMode {
				tk.Reset(1 * time.Second)
				fastMode = false
			}

			// 1. Tail-rescue stalled chunks ONLY when streams are actually active
			if streamCnt > 0 {
				minRtt := int64(80_000)
				s.sfMu.RLock()
				for _, sf := range s.subflows {
					if sf.IsAlive() && sf.EffectiveRTTUs() < minRtt {
						minRtt = sf.EffectiveRTTUs()
					}
				}
				s.sfMu.RUnlock()
				thresh := time.Duration(minRtt*5) * time.Microsecond
				if thresh < 500*time.Millisecond {
					thresh = 500 * time.Millisecond
				}
				for _, st := range list {
					st.rescueStalled(now, thresh)
				}
			}

			nowMs := now.UnixMilli()
			if nowMs-lastRateMs < 950 {
				continue
			}
			lastRateMs = nowMs
			recentlyActive := streamCnt > 0 || (now.Unix()-s.lastActTs.Load() < 15)

			// 2. Sample throughput & evaluate throttle when active (and once on entering idle to zero out displayed speed)
			if recentlyActive || nowMs-lastPingMs >= 18_000 {
				s.evaluateThrottle()
			}

			// 3. Adaptive heartbeat: 3s while active, 18s while idle (saves ~83% mobile 5G/Wi-Fi radio wakeups)
			// Server only probes proactively when streams are active; idle server only replies PONG.
			pingInterval := int64(18_000)
			deadTimeout := int64(48_000)
			if recentlyActive {
				pingInterval = 3_000
				deadTimeout = 25_000
			}
			if nowMs-lastPingMs < pingInterval {
				continue
			}
			lastPingMs = nowMs
			var stale []*Subflow
			s.sfMu.RLock()
			for _, sf := range s.subflows {
				if !sf.IsAlive() {
					continue
				}
				if nowMs-sf.lastRxTs.Load() > deadTimeout {
					stale = append(stale, sf)
					continue
				}
				if !s.isServer || streamCnt > 0 {
					sf.SendPing()
				}
			}
			s.sfMu.RUnlock()
			for _, sf := range stale {
				sf.Close()
			}
		}
	}
}

// evaluateThrottle only marks a subflow penalized when real heavy traffic is flowing
// and that path persistently fails to ramp up compared to healthy peer paths.
func (s *Session) evaluateThrottle() {
	const heavyTotalBps = uint64(1_200_000) // >= 1.2 MB/s aggregate traffic
	const slowCapBps = uint64(500_000)      // < 500 KB/s (~4 Mbps)

	s.sfMu.RLock()
	alive := make([]*Subflow, 0, len(s.subflows))
	for _, sf := range s.subflows {
		if sf.IsAlive() {
			alive = append(alive, sf)
		}
	}
	s.sfMu.RUnlock()

	if len(alive) == 0 {
		return
	}
	nowMs := time.Now().UnixMilli()
	rates := make([]uint64, len(alive))
	var totalRate uint64
	minRtt := int64(math.MaxInt64)
	for i, sf := range alive {
		rx, tx := sf.SampleRates()
		r := rx + tx
		rates[i] = r
		totalRate += r
		if nowMs >= sf.penaltyTs.Load() {
			if u := sf.EffectiveRTTUs(); u < minRtt {
				minRtt = u
			}
		}
	}
	if len(alive) < 2 || totalRate < heavyTotalBps {
		for _, sf := range alive {
			sf.slowStrikes.Store(0)
			sf.rescueHits.Store(0)
		}
		return
	}
	for i, sf := range alive {
		if nowMs < sf.penaltyTs.Load() {
			continue
		}
		var peerSum uint64
		var peerCnt uint64
		for j, other := range alive {
			if i != j && nowMs >= other.penaltyTs.Load() {
				peerSum += rates[j]
				peerCnt++
			}
		}
		if peerCnt == 0 {
			continue
		}
		peerAvg := peerSum / peerCnt
		rescues := sf.rescueHits.Swap(0)
		rttHigh := minRtt < math.MaxInt64 && sf.EffectiveRTTUs() > minRtt*25/10
		stalled := sf.inflight.Load() >= 3 || rescues >= 2 || rttHigh
		if rates[i] < slowCapBps && rates[i]*4 < peerAvg && stalled {
			if sf.slowStrikes.Add(1) >= 2 {
				sf.MarkThrottled(15 * time.Second)
			}
		} else {
			sf.slowStrikes.Store(0)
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
