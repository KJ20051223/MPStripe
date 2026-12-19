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
)

var (
	ErrStreamClosed = errors.New("mpstripe stream closed")
	ErrNoSubflow    = errors.New("no healthy subflow available")
)

type sentChunk struct {
	seq      uint32
	subflow  *Subflow
	frame    *Frame
	sentAt   time.Time
	rescued  bool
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
	txMu       sync.Mutex
	nextTxSeq  uint32
	sendWin    int32 // remaining remote receive window in chunks
	winCond    *sync.Cond
	unacked    map[uint32]*sentChunk
	txClosed   bool
	closed     atomic.Bool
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
		for st.sendWin <= 0 && !st.txClosed && !st.closed.Load() {
			st.winCond.Wait()
		}
		if st.txClosed || st.closed.Load() {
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
			if st.closed.Load() || st.txClosed {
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
		sc := &sentChunk{seq: seq, subflow: sf, frame: f, sentAt: time.Now()}
		st.txMu.Lock()
		if !st.closed.Load() {
			st.unacked[seq] = sc
		}
		st.txMu.Unlock()
		if !sf.EnqueueData(f) {
			fb := st.sess.pickFallbackSubflow(sf.ID)
			if fb == nil {
				st.Close()
				return written, ErrNoSubflow
			}
			st.txMu.Lock()
			if cur, ok := st.unacked[seq]; ok {
				cur.subflow = fb
				cur.sentAt = time.Now()
			}
			st.txMu.Unlock()
			if !fb.EnqueueData(f) {
				st.Close()
				return written, ErrNoSubflow
			}
		}

		written += n
		p = p[n:]
	}
	return written, nil
}

func (st *Stream) CloseWrite() error {
	st.txMu.Lock()
	if st.txClosed {
		st.txMu.Unlock()
		return nil
	}
	st.txClosed = true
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
	st.txClosed = true
	for _, sc := range st.unacked {
		if sc.subflow != nil {
			if cur := sc.subflow.inflight.Add(-1); cur < 0 {
				sc.subflow.inflight.Store(0)
			}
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
	sc, ok := st.unacked[seq]
	if ok {
		delete(st.unacked, seq)
	}
	st.txMu.Unlock()
	if ok && sc.subflow != nil {
		sc.subflow.OnAck()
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
	st.txClosed = true
	for _, sc := range st.unacked {
		if sc.subflow != nil {
			if cur := sc.subflow.inflight.Add(-1); cur < 0 {
				sc.subflow.inflight.Store(0)
			}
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

// rescueStalled detects chunks stuck on a throttled/broken subflow and retransmits them on a fast path.
func (st *Stream) rescueStalled(now time.Time, threshold time.Duration) {
	st.txMu.Lock()
	if st.closed.Load() || len(st.unacked) == 0 {
		st.txMu.Unlock()
		return
	}
	var toRescue []*sentChunk
	for _, sc := range st.unacked {
		if !sc.subflow.IsAlive() || (!sc.rescued && now.Sub(sc.sentAt) > threshold) {
			toRescue = append(toRescue, sc)
		}
	}
	st.txMu.Unlock()

	for _, sc := range toRescue {
		badID := uint32(0)
		if sc.subflow != nil {
			badID = sc.subflow.ID
			sc.subflow.rescueHits.Add(1)
			if cur := sc.subflow.inflight.Add(-1); cur < 0 {
				sc.subflow.inflight.Store(0)
			}
		}
		alt := st.sess.pickFallbackSubflow(badID)
		if alt == nil {
			continue
		}
		if alt.EnqueueData(sc.frame) {
			st.txMu.Lock()
			if cur, ok := st.unacked[sc.seq]; ok {
				cur.subflow = alt
				cur.sentAt = time.Now()
				cur.rescued = true
			}
			st.txMu.Unlock()
		}
	}
}
