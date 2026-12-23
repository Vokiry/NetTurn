package homeclient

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
	"sync"
	"sync/atomic"
	"time"

	"github.com/Vokiry/NetTurn/core/crypto"
	"github.com/Vokiry/NetTurn/core/host"
	"github.com/Vokiry/NetTurn/core/pairing"
	"github.com/Vokiry/NetTurn/core/protocol"
)

// Client подключается к NetTurn Home Host по Invite URI (netturn://v1/...)
// и предоставляет локальный Dual Proxy (SOCKS5 + HTTP CONNECT) без root и TUN.
type Client struct {
	invite    *pairing.InvitePayload
	peerAddr  *net.UDPAddr
	key       []byte
	obfsCfg   *protocol.RTPConfig
	obfsState *protocol.RTPState

	udpConn  *net.UDPConn
	listener net.Listener

	nextStreamID atomic.Uint32
	streamsMu    sync.Mutex
	streams      map[uint32]*clientStream
	authCh       chan error

	ctx      context.Context
	cancel   context.CancelFunc
	stopOnce sync.Once
}

type clientStream struct {
	openCh  chan error
	pipeW   *io.PipeWriter
	pipeR   *io.PipeReader
	closed  atomic.Bool
}

// NewFromInvite создает клиент NetTurn Home из ссылки netturn://v1/...
func NewFromInvite(inviteURI string, peerOverride string) (*Client, error) {
	inv, err := pairing.DecodeURI(inviteURI)
	if err != nil {
		return nil, err
	}
	targetPeer := strings.TrimSpace(peerOverride)
	if targetPeer == "" {
		targetPeer = strings.TrimSpace(inv.DirectPeer)
	}
	if targetPeer == "" {
		return nil, errors.New("homeclient: no host peer address in invite (pass -peer or configure host listen_udp)")
	}
	udpAddr, err := net.ResolveUDPAddr("udp", targetPeer)
	if err != nil {
		return nil, fmt.Errorf("homeclient: resolve peer %s: %w", targetPeer, err)
	}
	key, err := crypto.DeriveKey(inv.Secret)
	if err != nil {
		return nil, err
	}

	return &Client{
		invite:    inv,
		peerAddr:  udpAddr,
		key:       key,
		obfsCfg:   protocol.NewRTPConfig(protocol.ObfsAudio),
		obfsState: protocol.NewRTPState(),
		streams:   make(map[uint32]*clientStream),
		authCh:    make(chan error, 1),
	}, nil
}

// Start устанавливает E2EE-соединение с домашним хостом, проверяет аутентификацию
// и поднимает локальный Dual SOCKS5/HTTP прокси на listenProxyAddr (например, "127.0.0.1:24066").
func (c *Client) Start(ctx context.Context, listenProxyAddr string) error {
	c.ctx, c.cancel = context.WithCancel(ctx)

	udpConn, err := net.DialUDP("udp", nil, c.peerAddr)
	if err != nil {
		return fmt.Errorf("homeclient: dial udp %s: %w", c.peerAddr, err)
	}
	c.udpConn = udpConn

	go c.readLoop()

	// Отправляем зашифрованный Auth-фрейм с индивидуальными учётными данными устройства
	authPayload := host.EncodeAuthPayload(c.invite.DeviceID, c.invite.Secret)
	if err := c.sendFrame(host.FrameTypeAuth, 0, authPayload); err != nil {
		c.Close()
		return fmt.Errorf("homeclient: send auth: %w", err)
	}

	select {
	case err := <-c.authCh:
		if err != nil {
			c.Close()
			return fmt.Errorf("homeclient: auth rejected: %w", err)
		}
	case <-time.After(5 * time.Second):
		c.Close()
		return errors.New("homeclient: auth timeout (host unreachable or device revoked)")
	case <-c.ctx.Done():
		c.Close()
		return c.ctx.Err()
	}

	if listenProxyAddr == "" {
		listenProxyAddr = "127.0.0.1:24066"
	}
	ln, err := net.Listen("tcp", listenProxyAddr)
	if err != nil {
		c.Close()
		return fmt.Errorf("homeclient: listen proxy %s: %w", listenProxyAddr, err)
	}
	c.listener = ln

	go c.acceptLoop()
	go c.keepaliveLoop()
	return nil
}

// ProxyAddr возвращает локальный адрес SOCKS5/HTTP прокси.
func (c *Client) ProxyAddr() string {
	if c.listener == nil {
		return ""
	}
	return c.listener.Addr().String()
}

func (c *Client) sendFrame(frameType byte, streamID uint32, payload []byte) error {
	frame := host.EncodeTunnelFrame(frameType, streamID, payload)
	wire, err := protocol.WrapPacket(c.key, frame, c.obfsCfg, c.obfsState)
	if err != nil {
		return err
	}
	_, err = c.udpConn.Write(wire)
	return err
}

func (c *Client) readLoop() {
	buf := make([]byte, 4096)
	plainBuf := make([]byte, 4096)

	for {
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		n, err := c.udpConn.Read(buf)
		if err != nil {
			if c.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}

		decLen, err := protocol.UnwrapPacket(c.key, buf[:n], plainBuf)
		if err != nil {
			continue
		}

		fType, streamID, payload, ok := host.DecodeTunnelFrame(plainBuf[:decLen])
		if !ok {
			continue
		}

		switch fType {
		case host.FrameTypeAuthOK:
			select {
			case c.authCh <- nil:
			default:
			}
		case host.FrameTypeAuthErr:
			select {
			case c.authCh <- errors.New(string(payload)):
			default:
			}
		case host.FrameTypeOpenOK:
			c.streamsMu.Lock()
			st := c.streams[streamID]
			c.streamsMu.Unlock()
			if st != nil {
				select {
				case st.openCh <- nil:
				default:
				}
			}
		case host.FrameTypeOpenErr:
			c.streamsMu.Lock()
			st := c.streams[streamID]
			c.streamsMu.Unlock()
			if st != nil {
				select {
				case st.openCh <- errors.New(string(payload)):
				default:
				}
			}
		case host.FrameTypeData:
			c.streamsMu.Lock()
			st := c.streams[streamID]
			c.streamsMu.Unlock()
			if st != nil && !st.closed.Load() && len(payload) > 0 {
				_, _ = st.pipeW.Write(payload)
			}
		case host.FrameTypeClose:
			c.closeStreamLocal(streamID)
		}
	}
}

func (c *Client) keepaliveLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			var ts [8]byte
			binary.BigEndian.PutUint64(ts[:], uint64(time.Now().UnixNano()))
			_ = c.sendFrame(host.FrameTypePing, 0, ts[:])
		}
	}
}

func (c *Client) acceptLoop() {
	for {
		conn, err := c.listener.Accept()
		if err != nil {
			if c.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		go c.handleLocalConn(conn)
	}
}

func (c *Client) handleLocalConn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	first, err := br.Peek(1)
	if err != nil {
		return
	}

	if first[0] == 0x05 {
		c.handleSOCKS5(conn, br)
	} else {
		c.handleHTTP(conn, br)
	}
}

func (c *Client) handleSOCKS5(conn net.Conn, br *bufio.Reader) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	var reqHdr [4]byte
	if _, err := io.ReadFull(br, reqHdr[:]); err != nil || reqHdr[1] != 0x01 {
		_, _ = conn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}

	var targetHost string
	switch reqHdr[3] {
	case 0x01:
		var ip [4]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return
		}
		targetHost = net.IP(ip[:]).String()
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(br, l[:]); err != nil {
			return
		}
		dom := make([]byte, l[0])
		if _, err := io.ReadFull(br, dom); err != nil {
			return
		}
		targetHost = string(dom)
	case 0x04:
		var ip [16]byte
		if _, err := io.ReadFull(br, ip[:]); err != nil {
			return
		}
		targetHost = net.IP(ip[:]).String()
	default:
		return
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(br, portBuf[:]); err != nil {
		return
	}
	targetAddr := net.JoinHostPort(targetHost, strconv.Itoa(int(binary.BigEndian.Uint16(portBuf[:]))))

	streamID, st, err := c.openRemoteStream(targetAddr)
	if err != nil {
		_, _ = conn.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	c.pumpStream(streamID, st, conn, br)
}

func (c *Client) handleHTTP(conn net.Conn, br *bufio.Reader) {
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	targetAddr := req.Host
	if !strings.Contains(targetAddr, ":") {
		if req.Method == http.MethodConnect {
			targetAddr += ":443"
		} else {
			targetAddr += ":80"
		}
	}

	streamID, st, err := c.openRemoteStream(targetAddr)
	if err != nil {
		_, _ = conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}

	if req.Method == http.MethodConnect {
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		c.pumpStream(streamID, st, conn, br)
		return
	}

	// Обычный HTTP-запрос: пересылаем запрос на хост и ждём полный ответ, не закрывая поток до прихода ответа.
	req.Header.Set("Connection", "close")
	var reqBuf strings.Builder
	if err := req.Write(&reqBuf); err != nil {
		_ = c.sendFrame(host.FrameTypeClose, streamID, nil)
		c.closeStreamLocal(streamID)
		return
	}
	rawReq := []byte(reqBuf.String())
	for len(rawReq) > 0 {
		chunk := rawReq
		if len(chunk) > host.MaxChunkSize {
			chunk = rawReq[:host.MaxChunkSize]
		}
		if err := c.sendFrame(host.FrameTypeData, streamID, chunk); err != nil {
			c.closeStreamLocal(streamID)
			return
		}
		rawReq = rawReq[len(chunk):]
	}

	_, _ = io.Copy(conn, st.pipeR)
	_ = c.sendFrame(host.FrameTypeClose, streamID, nil)
	c.closeStreamLocal(streamID)
}

func (c *Client) openRemoteStream(targetAddr string) (uint32, *clientStream, error) {
	streamID := c.nextStreamID.Add(1)
	pr, pw := io.Pipe()
	st := &clientStream{
		openCh: make(chan error, 1),
		pipeR:  pr,
		pipeW:  pw,
	}

	c.streamsMu.Lock()
	c.streams[streamID] = st
	c.streamsMu.Unlock()

	if err := c.sendFrame(host.FrameTypeOpen, streamID, []byte(targetAddr)); err != nil {
		c.closeStreamLocal(streamID)
		return 0, nil, err
	}

	select {
	case err := <-st.openCh:
		if err != nil {
			c.closeStreamLocal(streamID)
			return 0, nil, err
		}
		return streamID, st, nil
	case <-time.After(10 * time.Second):
		c.closeStreamLocal(streamID)
		return 0, nil, errors.New("open stream timeout")
	case <-c.ctx.Done():
		c.closeStreamLocal(streamID)
		return 0, nil, c.ctx.Err()
	}
}

func (c *Client) pumpStream(streamID uint32, st *clientStream, localWriter io.Writer, localReader io.Reader) {
	var wg sync.WaitGroup
	wg.Add(2)

	// Host -> Local
	go func() {
		defer wg.Done()
		_, _ = io.Copy(localWriter, st.pipeR)
	}()

	// Local -> Host
	go func() {
		defer wg.Done()
		buf := make([]byte, host.MaxChunkSize)
		for {
			n, err := localReader.Read(buf)
			if n > 0 {
				if sErr := c.sendFrame(host.FrameTypeData, streamID, buf[:n]); sErr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		_ = c.sendFrame(host.FrameTypeClose, streamID, nil)
		c.closeStreamLocal(streamID)
	}()

	wg.Wait()
}

func (c *Client) closeStreamLocal(streamID uint32) {
	c.streamsMu.Lock()
	st, ok := c.streams[streamID]
	if ok {
		delete(c.streams, streamID)
	}
	c.streamsMu.Unlock()

	if ok && st != nil && st.closed.CompareAndSwap(false, true) {
		_ = st.pipeW.Close()
		_ = st.pipeR.Close()
	}
}

// Close останавливает клиент и освобождает сокеты.
func (c *Client) Close() {
	c.stopOnce.Do(func() {
		if c.cancel != nil {
			c.cancel()
		}
		if c.listener != nil {
			_ = c.listener.Close()
		}
		if c.udpConn != nil {
			_ = c.udpConn.Close()
		}
		c.streamsMu.Lock()
		for id, st := range c.streams {
			if st.closed.CompareAndSwap(false, true) {
				_ = st.pipeW.Close()
				_ = st.pipeR.Close()
			}
			delete(c.streams, id)
		}
		c.streamsMu.Unlock()
	})
}
