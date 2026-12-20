package proto

import "errors"

const (
	MaxReorderChunks = 192 // ~6 MiB upper bound per stream (balanced for mobile 48MiB memory limit)
	InitialWindow    = 144 // ~4.5 MiB initial receive window
)

var ErrReorderOverflow = errors.New("reorder buffer overflow")

// ReorderBuffer reassembles out-of-order stream chunks strictly by sequence number.
type ReorderBuffer struct {
	nextSeq uint32
	chunks  map[uint32][]byte
	finSeen bool
	finSeq  uint32
}

func NewReorderBuffer() *ReorderBuffer {
	return &ReorderBuffer{
		chunks: make(map[uint32][]byte, 64),
	}
}

// Push inserts a chunk into the reorder buffer. Duplicate or already-consumed chunks are ignored.
// Returns true if the chunk was newly buffered, false if duplicate/old.
func (rb *ReorderBuffer) Push(seq uint32, data []byte) (bool, error) {
	if seq < rb.nextSeq {
		return false, nil
	}
	if _, exists := rb.chunks[seq]; exists {
		return false, nil
	}
	if len(rb.chunks) >= MaxReorderChunks && seq != rb.nextSeq {
		return false, ErrReorderOverflow
	}
	// Take ownership of data directly (already freshly allocated by ReadFrame) to avoid double-copy GC churn.
	rb.chunks[seq] = data
	return true, nil
}

func (rb *ReorderBuffer) MarkFin(finalSeq uint32) {
	rb.finSeen = true
	rb.finSeq = finalSeq
}

// PopContiguous drains all consecutive chunks starting at nextSeq.
// Returns (chunks, reachedEOF).
func (rb *ReorderBuffer) PopContiguous() ([][]byte, bool) {
	var out [][]byte
	for {
		b, ok := rb.chunks[rb.nextSeq]
		if !ok {
			break
		}
		delete(rb.chunks, rb.nextSeq)
		rb.nextSeq++
		out = append(out, b)
	}
	eof := rb.finSeen && rb.nextSeq >= rb.finSeq
	return out, eof
}

func (rb *ReorderBuffer) PendingCount() int {
	return len(rb.chunks)
}
