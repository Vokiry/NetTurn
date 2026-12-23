package host

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ExitDialer открывает исходящие TCP/UDP соединения на домашнем ПК в user-space
// (без root и iptables): напрямую через провайдера или через локальный upstream SOCKS5/HTTP прокси.
type ExitDialer struct {
	cfg     ExitConfig
	timeout time.Duration
}

// NewExitDialer создает новый user-space выходной диалер.
func NewExitDialer(cfg ExitConfig) *ExitDialer {
	return &ExitDialer{
		cfg:     cfg,
		timeout: 10 * time.Second,
	}
}

// DialContext устанавливает исходящее соединение до targetAddr (host:port) согласно политике ExitConfig.
func (d *ExitDialer) DialContext(ctx context.Context, network, targetAddr string) (net.Conn, error) {
	if d.cfg.Mode == ExitUpstream && d.cfg.UpstreamAddr != "" && strings.HasPrefix(network, "tcp") {
		switch strings.ToLower(strings.TrimSpace(d.cfg.UpstreamType)) {
		case "http", "https":
			return d.dialViaHTTPConnect(ctx, targetAddr)
		default:
			return d.dialViaSOCKS5(ctx, targetAddr)
		}
	}

	dialer := &net.Dialer{Timeout: d.timeout}
	return dialer.DialContext(ctx, network, targetAddr)
}

func (d *ExitDialer) dialViaSOCKS5(ctx context.Context, targetAddr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("exit socks5: split target: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("exit socks5: invalid port %q", portStr)
	}

	dialer := &net.Dialer{Timeout: d.timeout}
	conn, err := dialer.DialContext(ctx, "tcp", d.cfg.UpstreamAddr)
	if err != nil {
		return nil, fmt.Errorf("exit socks5: dial upstream %s: %w", d.cfg.UpstreamAddr, err)
	}

	_ = conn.SetDeadline(time.Now().Add(d.timeout))

	// Greeting: VER=5, NMETHODS=1, METHOD=0 (No Auth)
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	var greetResp [2]byte
	if _, err := io.ReadFull(conn, greetResp[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if greetResp[0] != 0x05 || greetResp[1] != 0x00 {
		_ = conn.Close()
		return nil, errors.New("exit socks5: upstream rejected no-auth method")
	}

	// CONNECT request
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			_ = conn.Close()
			return nil, errors.New("exit socks5: domain name too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, []byte(host)...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], uint16(port))
	req = append(req, portBuf[:]...)

	if _, err := conn.Write(req); err != nil {
		_ = conn.Close()
		return nil, err
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if hdr[1] != 0x00 {
		_ = conn.Close()
		return nil, fmt.Errorf("exit socks5: upstream connect failed (code 0x%02x)", hdr[1])
	}

	// Дочитываем BND.ADDR + BND.PORT
	switch hdr[3] {
	case 0x01:
		_, err = io.CopyN(io.Discard, conn, 4+2)
	case 0x03:
		var l [1]byte
		if _, err = io.ReadFull(conn, l[:]); err == nil {
			_, err = io.CopyN(io.Discard, conn, int64(l[0])+2)
		}
	case 0x04:
		_, err = io.CopyN(io.Discard, conn, 16+2)
	default:
		err = errors.New("exit socks5: unknown address type in reply")
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func (d *ExitDialer) dialViaHTTPConnect(ctx context.Context, targetAddr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: d.timeout}
	conn, err := dialer.DialContext(ctx, "tcp", d.cfg.UpstreamAddr)
	if err != nil {
		return nil, fmt.Errorf("exit http: dial upstream %s: %w", d.cfg.UpstreamAddr, err)
	}

	_ = conn.SetDeadline(time.Now().Add(d.timeout))

	reqStr := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Connection: Keep-Alive\r\n\r\n", targetAddr, targetAddr)
	if _, err := conn.Write([]byte(reqStr)); err != nil {
		_ = conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("exit http: read connect response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("exit http: upstream returned status %d", resp.StatusCode)
	}

	_ = conn.SetDeadline(time.Time{})
	return &bufferedExitConn{Conn: conn, r: br}, nil
}

type bufferedExitConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedExitConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}
