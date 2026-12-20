package proto

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"
)

func TestSingleConnection5PathStriping(t *testing.T) {
	psk := []byte("test-mpstripe-secret-key-32bytes!")
	clientSess := NewSession(0x1122334455667788, false)
	serverSess := NewSession(0x1122334455667788, true)
	defer clientSess.Close()
	defer serverSess.Close()

	// Wire 5 real local TCP subflows between clientSess and serverSess
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for i := uint32(1); i <= 5; i++ {
		accCh := make(chan net.Conn, 1)
		go func() {
			sc, _ := ln.Accept()
			accCh <- sc
		}()
		cConn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		sConn := <-accCh
		hdr, nonce, err := BuildHandshake(psk, clientSess.ID)
		if err != nil {
			t.Fatal(err)
		}
		sid, snonce, ok := ParseHandshake(psk, hdr)
		if !ok || sid != clientSess.ID {
			t.Fatalf("handshake parse failed: ok=%v sid=%x", ok, sid)
		}
		cc, err := NewCryptoConn(cConn, cConn, psk, nonce, false)
		if err != nil {
			t.Fatal(err)
		}
		sc, err := NewCryptoConn(sConn, sConn, psk, snonce, true)
		if err != nil {
			t.Fatal(err)
		}
		csf := NewSubflow(i, "relay", cConn, cc)
		clientSess.AddSubflow(csf)
		csf.EnqueueCtrl(&Frame{Type: FrameHello, Seq: LocalCaps, Extra: i, Payload: []byte("relay")})
		serverSess.AddSubflow(NewSubflow(i, "relay", sConn, sc))
	}

	// Open 1 SINGLE logical stream and send 2 MiB through it!
	payload := make([]byte, 2*1024*1024)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	recvDone := make(chan []byte, 1)
	go func() {
		st, err := serverSess.AcceptStream()
		if err != nil {
			t.Errorf("accept failed: %v", err)
			return
		}
		defer st.Close()
		got, err := io.ReadAll(st)
		if err != nil {
			t.Errorf("read failed: %v", err)
			return
		}
		recvDone <- got
	}()

	st, err := clientSess.OpenStream(TargetDefault, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(payload); err != nil {
		t.Fatal(err)
	}
	_ = st.CloseWrite()

	select {
	case got := <-recvDone:
		if !bytes.Equal(got, payload) {
			t.Fatalf("payload mismatch: got %d bytes, want %d", len(got), len(payload))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for 2MiB striped stream")
	}

	// Verify ALL 5 subflows carried chunks of this SINGLE connection, measured pure PING RTT, and zero false throttle penalty!
	time.Sleep(150 * time.Millisecond)
	activePaths := 0
	for _, st := range clientSess.Stats() {
		if st.TxChunks > 0 {
			activePaths++
		}
		if st.Penalized {
			t.Fatalf("unexpected false throttle penalty on healthy subflow #%d", st.ID)
		}
		if st.RTTMs <= 0 || st.RTTMs > 500 {
			t.Fatalf("unexpected pure PING RTT on subflow #%d: %.2f ms", st.ID, st.RTTMs)
		}
	}
	if activePaths < 5 {
		t.Fatalf("expected all 5 subflows to carry striped chunks, got %d: %+v", activePaths, clientSess.Stats())
	}

	// Verify short-stream anti-resurrection: a late duplicate FrameOpen for a closed stream must NOT reopen it
	shortSt, err := clientSess.OpenStream(TargetDefault, "")
	if err != nil {
		t.Fatal(err)
	}
	srvShort, err := serverSess.AcceptStream()
	if err != nil {
		t.Fatal(err)
	}
	_ = shortSt.Close()
	_ = srvShort.Close()
	time.Sleep(50 * time.Millisecond)
	// Inject a synthetic late duplicate FrameOpen with the closed stream's ID
	clientSess.sendCtrlAny(&Frame{Type: FrameOpen, StreamID: shortSt.ID, Extra: uint32(TargetDefault)})
	select {
	case ghost := <-serverSess.acceptCh:
		t.Fatalf("late duplicate FrameOpen resurrected closed stream #%d", ghost.ID)
	case <-time.After(150 * time.Millisecond):
	}
}
