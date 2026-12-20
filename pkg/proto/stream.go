package proto

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

const (
	SmallFlowThreshold = 2  // first 2 chunks take lowest-RTT path; >=2 stripe across ALL healthy paths
	WinUpdateThreshold = 48 // send WINDOW_UPDATE after consuming 48 chunks
	MaxChunkRescues    = 3  // allow up to 3 cross-path rescues per stalled chunk
)

var (
	ErrStreamClosed = errors.New("mpstripe stream closed")
	ErrNoSubflow    = errors.New("no healthy subflow available")
)

type sentChunk struct {
	seq     uint32
	subflow *Subflow
	frame   *Frame
	sentAt  time.Time
	rescues int
}

// Stream is a single full-duplex logical TCP stream striped across all active subflows.
type Stream struct {
	ID         uint32
	Target     byte
	TargetAddr string
	sess       *Session

	// Receive side
	rxMu       sync.Mutex
	rb         *ReorderBuffer
	ready      [][]byte
	readyOff   int
	rxEOF      bool
	rxClosed   bool
	rxCond     *sync.Cond
	consumed   uint32

	// Send side
	txMu      sync.Mutex
	nextTxSeq uint32
	sendWin   int32 // remaining remote receive window in chunks
	winCond   *sync.Cond
	unacked   map[uint32]*sentChunk
	txClosed  atomic.Bool
	closed    atomic.Bool
}

func newStream(sess *Session, id uint32, target byte, targetAddr string) *Stream {
	st := &Stream{
		ID:         id,
		Target:     target,
		TargetAddr: targetAddr,
		sess:       sess,
		rb:         NewReorderBuffer(),
		sendWin:    InitialWindow,
		unacked:    make(map[uint32]*sentChunk, 64),
	}
	st.rxCond = sync.NewCond(&st.rxMu)
	st.winCond = sync.NewCond(&st.txMu)
	return st
}

func (st *Stream) Read(p []byte) (int, error) {
	st.rxMu.Lock()
	for len(st.ready) == 0 && !st.rxEOF && !st.rxClosed {
		st.rxCond.Wait()
	}
	if len(st.ready) == 0 {
		eof := st.rxEOF
		st.rxMu.Unlock()
		if eof {
			return 0, io.EOF
		}
		return 0, ErrStreamClosed
	}
	n := copy(p, st.ready[0][st.readyOff:])
	st.readyOff += n
	var winCredit uint32
	if st.readyOff >= len(st.ready[0]) {
		st.ready = st.ready[1:]
		st.readyOff = 0
		st.consumed++
		if st.consumed >= WinUpdateThreshold {
			winCredit = st.consumed
			st.consumed = 0
		}
	}
	st.rxMu.Unlock()
	if winCredit > 0 {
		st.sess.sendCtrlAny(&Frame{Type: FrameWindow, StreamID: st.ID, Extra: winCredit})
	}
	return n, nil
}

func (st *Stream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > MaxChunkSize {
			n = MaxChunkSize
		}
		chunk := make([]byte, n)
		copy(chunk, p[:n])

		st.txMu.Lock()
		for st.sendWin <= 0 && !st.txClosed.Load() && !st.closed.Load() {
			st.winCond.Wait()
		}
		if st.txClosed.Load() || st.closed.Load() {
			st.txMu.Unlock()
			return written, ErrStreamClosed
		}
		seq := st.nextTxSeq
		st.nextTxSeq++
		st.sendWin--
		f := &Frame{Type: FrameData, StreamID: st.ID, Seq: seq, Payload: chunk}
		st.txMu.Unlock()

		var sf *Subflow
		for {
			if st.closed.Load() || st.txClosed.Load() {
				return written, ErrStreamClosed
			}
			picked, anyAlive := st.sess.pickSubflowWithBudget(seq)
			if picked != nil {
				sf = picked
				break
			}
			if !anyAlive {
				st.Close()
				return written, ErrNoSubflow
			}
			select {
			case <-st.sess.slotCh:
			case <-st.sess.closed:
				return written, ErrStreamClosed
			case <-time.After(15 * time.Millisecond):
			}
		}
		// Pre-register seq with subflow=nil so an ultra-low-latency ACK can never outrun unacked insertion,
		// while Close() never decrements inflight for a chunk that failed to enqueue.
		now := time.Now()
		st.txMu.Lock()
		if st.closed.Load() || st.unacked == nil {
			st.txMu.Unlock()
			return written, ErrStreamClosed
		}
		st.unacked[seq] = &sentChunk{seq: seq, subflow: nil, frame: f, sentAt: now}
		st.txMu.Unlock()

		used := sf
		if !used.EnqueueData(f) {
			fb := st.sess.pickFallbackSubflow(sf.ID)
			if fb == nil || !fb.EnqueueData(f) {
				st.txMu.Lock()
				delete(st.unacked, seq)
				st.txMu.Unlock()
				st.Close()
				return written, ErrNoSubflow
			}
			used = fb
		}
		earlyAcked := false
		st.txMu.Lock()
		if cur, ok := st.unacked[seq]; ok && !st.closed.Load() {
			cur.subflow = used
			cur.sentAt = time.Now()
		} else if !st.closed.Load() {
			// ACK already arrived and removed seq before we returned from EnqueueData
			earlyAcked = true
		} else {
			used.decInflight()
		}
		st.txMu.Unlock()
		if earlyAcked {
			used.OnAck()
			st.sess.notifySlot()
		}

		written += n
		p = p[n:]
	}
	return written, nil
}

func (st *Stream) CloseWrite() error {
	st.txMu.Lock()
	if st.txClosed.Swap(true) {
		st.txMu.Unlock()
		return nil
	}
	finalSeq := st.nextTxSeq
	st.winCond.Broadcast()
	st.txMu.Unlock()
	st.sess.sendCtrlAny(&Frame{Type: FrameFin, StreamID: st.ID, Seq: finalSeq})
	return nil
}

func (st *Stream) Close() error {
	if !st.closed.CompareAndSwap(false, true) {
		return nil
	}
	st.txMu.Lock()
	st.txClosed.Store(true)
	for _, sc := range st.unacked {
		if sc.subflow != nil {
			sc.subflow.decInflight()
		}
	}
	st.unacked = nil
	st.winCond.Broadcast()
	st.txMu.Unlock()

	st.rxMu.Lock()
	st.rxClosed = true
	st.rxCond.Broadcast()
	st.rxMu.Unlock()

	st.sess.sendCtrlAny(&Frame{Type: FrameRst, StreamID: st.ID})
	st.sess.removeStream(st.ID)
	return nil
}

func (st *Stream) onData(seq uint32, payload []byte, sf *Subflow) {
	// Always ACK immediately on the same subflow so sender measures exact path RTT & frees cwnd
	sf.EnqueueCtrl(&Frame{Type: FrameAck, StreamID: st.ID, Seq: seq})

	st.rxMu.Lock()
	if st.rxClosed {
		st.rxMu.Unlock()
		return
	}
	_, err := st.rb.Push(seq, payload)
	if err != nil {
		st.rxMu.Unlock()
		_ = st.Close()
		return
	}
	chunks, eof := st.rb.PopContiguous()
	if len(chunks) > 0 {
		st.ready = append(st.ready, chunks...)
	}
	if eof {
		st.rxEOF = true
	}
	if len(chunks) > 0 || eof {
		st.rxCond.Broadcast()
	}
	st.rxMu.Unlock()
}

func (st *Stream) onFin(finalSeq uint32) {
	st.rxMu.Lock()
	if st.rxClosed {
		st.rxMu.Unlock()
		return
	}
	st.rb.MarkFin(finalSeq)
	chunks, eof := st.rb.PopContiguous()
	if len(chunks) > 0 {
		st.ready = append(st.ready, chunks...)
	}
	if eof {
		st.rxEOF = true
	}
	st.rxCond.Broadcast()
	st.rxMu.Unlock()
}

func (st *Stream) onAck(seq uint32) {
	st.txMu.Lock()
	var ackSF *Subflow
	if sc, ok := st.unacked[seq]; ok {
		ackSF = sc.subflow
		delete(st.unacked, seq)
	}
	st.txMu.Unlock()
	if ackSF != nil {
		ackSF.OnAck()
		st.sess.notifySlot()
	}
}

func (st *Stream) onWindow(credit uint32) {
	st.txMu.Lock()
	st.sendWin += int32(credit)
	st.winCond.Broadcast()
	st.txMu.Unlock()
}

func (st *Stream) onReset() {
	if !st.closed.CompareAndSwap(false, true) {
		return
	}
	st.txMu.Lock()
	st.txClosed.Store(true)
	for _, sc := range st.unacked {
		if sc.subflow != nil {
			sc.subflow.decInflight()
		}
	}
	st.unacked = nil
	st.winCond.Broadcast()
	st.txMu.Unlock()

	st.rxMu.Lock()
	st.rxClosed = true
	st.rxCond.Broadcast()
	st.rxMu.Unlock()
	st.sess.removeStream(st.ID)
}

type rescueCand struct {
	seq   uint32
	oldSF *Subflow
	frame *Frame
}

// rescueStalled detects chunks stuck on a throttled/broken subflow and retransmits them on a fast path.
func (st *Stream) rescueStalled(now time.Time, threshold time.Duration) {
	st.txMu.Lock()
	if st.closed.Load() || len(st.unacked) == 0 {
		st.txMu.Unlock()
		return
	}
	var cands []rescueCand
	for _, sc := range st.unacked {
		if sc.subflow == nil {
			continue
		}
		if !sc.subflow.IsAlive() || (sc.rescues < MaxChunkRescues && now.Sub(sc.sentAt) > threshold) {
			cands = append(cands, rescueCand{seq: sc.seq, oldSF: sc.subflow, frame: sc.frame})
		}
	}
	st.txMu.Unlock()

	for _, c := range cands {
		alt := st.sess.pickFallbackSubflow(c.oldSF.ID)
		if alt == nil || !alt.EnqueueData(c.frame) {
			continue
		}
		st.txMu.Lock()
		cur, ok := st.unacked[c.seq]
		if ok && !st.closed.Load() && cur.subflow == c.oldSF {
			c.oldSF.rescueHits.Add(1)
			c.oldSF.decInflight()
			cur.subflow = alt
			cur.sentAt = time.Now()
			cur.rescues++
			st.txMu.Unlock()
			st.sess.notifySlot()
		} else {
			st.txMu.Unlock()
			alt.decInflight()
		}
	}
}
