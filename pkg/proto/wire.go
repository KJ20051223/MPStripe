package proto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

const (
	HandshakeLen = 48
	MaxChunkSize = 32 * 1024
	MaxFrameSize = MaxChunkSize + 64

	FrameOpen   byte = 0x01
	FrameData   byte = 0x02
	FrameAck    byte = 0x03
	FrameFin    byte = 0x04
	FrameRst    byte = 0x05
	FramePing   byte = 0x06
	FramePong   byte = 0x07
	FrameHello    byte = 0x08
	FrameWindow   byte = 0x09
	FrameAckBatch byte = 0x0A

	CapAckBatch uint32 = 1 << 0
	LocalCaps   uint32 = CapAckBatch

	TargetDefault byte = 1
	TargetDirect  byte = 4
)

var (
	ErrBadHandshake = errors.New("invalid mpstripe handshake")
	ErrBadFrame     = errors.New("invalid mpstripe frame")
)

type Frame struct {
	Type     byte
	StreamID uint32
	Seq      uint32
	Extra    uint32 // window / subflow / target
	Payload  []byte
}

func deriveMask(psk, nonce []byte) [32]byte {
	h := sha256.New()
	h.Write(psk)
	h.Write(nonce)
	h.Write([]byte("mpstripe-v1-mask"))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func deriveAEAD(psk, nonce []byte, role string) (cipher.AEAD, error) {
	h := sha256.New()
	h.Write(psk)
	h.Write(nonce)
	h.Write([]byte("mpstripe-v1-key-" + role))
	sum := h.Sum(nil)
	blk, err := aes.NewCipher(sum[:16]) // AES-128-GCM (AES-NI accelerated)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func computeMAC(psk, nonce []byte, sessionID uint64, ts int64) []byte {
	mac := hmac.New(sha256.New, psk)
	mac.Write(nonce)
	var tmp [16]byte
	binary.BigEndian.PutUint64(tmp[0:8], sessionID)
	binary.BigEndian.PutUint64(tmp[8:16], uint64(ts))
	mac.Write(tmp[:])
	return mac.Sum(nil)[:16]
}

// BuildHandshake creates a 48-byte random-looking PSK-authenticated handshake.
func BuildHandshake(psk []byte, sessionID uint64) ([]byte, []byte, error) {
	hdr := make([]byte, HandshakeLen)
	if _, err := io.ReadFull(rand.Reader, hdr[0:16]); err != nil {
		return nil, nil, err
	}
	nonce := hdr[0:16]
	mask := deriveMask(psk, nonce)
	ts := time.Now().Unix()
	var plain [16]byte
	binary.BigEndian.PutUint64(plain[0:8], sessionID)
	binary.BigEndian.PutUint64(plain[8:16], uint64(ts))
	for i := 0; i < 16; i++ {
		hdr[16+i] = plain[i] ^ mask[i]
	}
	copy(hdr[32:48], computeMAC(psk, nonce, sessionID, ts))
	return hdr, nonce, nil
}

// ParseHandshake validates a 48-byte buffer and returns (sessionID, nonce, ok).
func ParseHandshake(psk, buf []byte) (uint64, []byte, bool) {
	if len(buf) < HandshakeLen {
		return 0, nil, false
	}
	nonce := buf[0:16]
	mask := deriveMask(psk, nonce)
	var plain [16]byte
	for i := 0; i < 16; i++ {
		plain[i] = buf[16+i] ^ mask[i]
	}
	sessionID := binary.BigEndian.Uint64(plain[0:8])
	ts := int64(binary.BigEndian.Uint64(plain[8:16]))
	now := time.Now().Unix()
	if now-ts > 180 || ts-now > 180 {
		return 0, nil, false
	}
	expected := computeMAC(psk, nonce, sessionID, ts)
	if !hmac.Equal(buf[32:48], expected) {
		return 0, nil, false
	}
	nc := make([]byte, 16)
	copy(nc, nonce)
	return sessionID, nc, true
}

type CryptoConn struct {
	r        io.Reader
	w        io.Writer
	tx       cipher.AEAD
	rx       cipher.AEAD
	txSeq    uint64
	rxSeq    uint64
	plainBuf []byte
	txBuf    []byte
	rxBuf    []byte
}

func NewCryptoConn(r io.Reader, w io.Writer, psk, nonce []byte, isServer bool) (*CryptoConn, error) {
	txRole, rxRole := "c2s", "s2c"
	if isServer {
		txRole, rxRole = "s2c", "c2s"
	}
	tx, err := deriveAEAD(psk, nonce, txRole)
	if err != nil {
		return nil, err
	}
	rx, err := deriveAEAD(psk, nonce, rxRole)
	if err != nil {
		return nil, err
	}
	return &CryptoConn{
		r: r, w: w, tx: tx, rx: rx,
		plainBuf: make([]byte, 13+MaxChunkSize+64), txBuf: make([]byte, 2, 2+MaxFrameSize+64),
		rxBuf: make([]byte, MaxFrameSize+64),
	}, nil
}

func (c *CryptoConn) WriteFrame(f *Frame) error {
	plen := len(f.Payload)
	if plen > MaxChunkSize+64 {
		return ErrBadFrame
	}
	plain := c.plainBuf[:13+plen]
	plain[0] = f.Type
	binary.BigEndian.PutUint32(plain[1:5], f.StreamID)
	binary.BigEndian.PutUint32(plain[5:9], f.Seq)
	binary.BigEndian.PutUint32(plain[9:13], f.Extra)
	if plen > 0 {
		copy(plain[13:], f.Payload)
	}
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:12], c.txSeq)
	c.txSeq++

	out := c.tx.Seal(c.txBuf[:2], nonce[:], plain, nil)
	binary.BigEndian.PutUint16(out[:2], uint16(len(out)-2))
	out[0] ^= byte(c.txSeq)
	out[1] ^= byte(c.txSeq >> 8)
	_, err := c.w.Write(out)
	return err
}

func (c *CryptoConn) ReadFrame() (*Frame, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
		return nil, err
	}
	seq := c.rxSeq
	c.rxSeq++
	hdr[0] ^= byte(c.rxSeq)
	hdr[1] ^= byte(c.rxSeq >> 8)
	ctLen := int(binary.BigEndian.Uint16(hdr[:]))
	if ctLen < 13+c.rx.Overhead() || ctLen > MaxFrameSize+64 {
		return nil, ErrBadFrame
	}
	if cap(c.rxBuf) < ctLen {
		c.rxBuf = make([]byte, ctLen)
	}
	ct := c.rxBuf[:ctLen]
	if _, err := io.ReadFull(c.r, ct); err != nil {
		return nil, err
	}
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:12], seq)
	plain, err := c.rx.Open(ct[:0], nonce[:], ct, nil)
	if err != nil {
		return nil, err
	}
	var payload []byte
	if len(plain) > 13 {
		payload = make([]byte, len(plain)-13)
		copy(payload, plain[13:])
	}
	return &Frame{
		Type:     plain[0],
		StreamID: binary.BigEndian.Uint32(plain[1:5]),
		Seq:      binary.BigEndian.Uint32(plain[5:9]),
		Extra:    binary.BigEndian.Uint32(plain[9:13]),
		Payload:  payload,
	}, nil
}
