package client

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"sync"

	"mpstripe/pkg/proto"
)

func (c *Client) startSocks5(listen string) error {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	c.addCloser(ln)
	log.Printf("[mpstripe] SOCKS5 listening on %s", listen)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.handleSocks5Conn(conn)
		}
	}()
	return nil
}

func (c *Client) handleSocks5Conn(conn net.Conn) {
	defer conn.Close()
	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	var req [4]byte
	if _, err := io.ReadFull(conn, req[:]); err != nil || req[0] != 0x05 || req[1] != 0x01 {
		return
	}
	var host string
	switch req[3] {
	case 0x01:
		var ip [4]byte
		if _, err := io.ReadFull(conn, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return
		}
		dom := make([]byte, l[0])
		if _, err := io.ReadFull(conn, dom); err != nil {
			return
		}
		host = string(dom)
	case 0x04:
		var ip [16]byte
		if _, err := io.ReadFull(conn, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	default:
		return
	}
	var pb [2]byte
	if _, err := io.ReadFull(conn, pb[:]); err != nil {
		return
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", binary.BigEndian.Uint16(pb[:])))
	st, err := c.sess.OpenStream(proto.TargetDirect, addr)
	if err != nil {
		_, _ = conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer st.Close()
	_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(st, conn); _ = st.CloseWrite() }()
	go func() { defer wg.Done(); _, _ = io.Copy(conn, st); if tc, ok := conn.(*net.TCPConn); ok { _ = tc.CloseWrite() } }()
	wg.Wait()
}
