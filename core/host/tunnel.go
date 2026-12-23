package host

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Vokiry/NetTurn/core/crypto"
	"github.com/Vokiry/NetTurn/core/protocol"
)

// Внутренний протокол мультиплексирования потоков NetTurn Home (поверх RTP v2 + ChaCha20-Poly1305 AEAD).
// Формат полезной нагрузки внутри расшифрованного RTP-пакета:
//   [0]     Type (1 byte)
//   [1..4]  StreamID (uint32 BigEndian)
//   [5..]   Payload (зависит от Type)
const (
	FrameTypeAuth    byte = 0x01 // [devIDLen:1][devID][secretLen:1][secret]
	FrameTypeAuthOK  byte = 0x02 // [ok]
	FrameTypeAuthErr byte = 0x03 // [msg]
	FrameTypeOpen    byte = 0x10 // StreamID + [targetAddr UTF-8 "host:port"]
	FrameTypeOpenOK  byte = 0x11 // StreamID
	FrameTypeOpenErr byte = 0x12 // StreamID + [err UTF-8]
	FrameTypeData    byte = 0x13 // StreamID + [raw bytes]
	FrameTypeClose   byte = 0x14 // StreamID
	FrameTypePing    byte = 0x20 // [8-byte timestamp]
	FrameTypePong    byte = 0x21 // [8-byte timestamp]

	FrameHeaderLen = 5
	MaxChunkSize   = 1024
)

// EncodeTunnelFrame кодирует внутренний фрейм мультиплексора.
func EncodeTunnelFrame(frameType byte, streamID uint32, payload []byte) []byte {
	out := make([]byte, FrameHeaderLen+len(payload))
	out[0] = frameType
	binary.BigEndian.PutUint32(out[1:5], streamID)
	copy(out[FrameHeaderLen:], payload)
	return out
}

// DecodeTunnelFrame декодирует внутренний фрейм мультиплексора.
func DecodeTunnelFrame(data []byte) (frameType byte, streamID uint32, payload []byte, ok bool) {
	if len(data) < FrameHeaderLen {
		return 0, 0, nil, false
	}
	return data[0], binary.BigEndian.Uint32(data[1:5]), data[FrameHeaderLen:], true
}

// EncodeAuthPayload кодирует учётные данные устройства для кадра FrameTypeAuth.
func EncodeAuthPayload(deviceID, secret string) []byte {
	out := make([]byte, 0, 2+len(deviceID)+len(secret))
	out = append(out, byte(len(deviceID)))
	out = append(out, []byte(deviceID)...)
	out = append(out, byte(len(secret)))
	out = append(out, []byte(secret)...)
	return out
}

// DecodeAuthPayload извлекает deviceID и secret из кадра FrameTypeAuth.
func DecodeAuthPayload(payload []byte) (deviceID, secret string, ok bool) {
	if len(payload) < 2 {
		return "", "", false
	}
	idLen := int(payload[0])
	if len(payload) < 1+idLen+1 {
		return "", "", false
	}
	deviceID = string(payload[1 : 1+idLen])
	secLen := int(payload[1+idLen])
	if len(payload) < 2+idLen+secLen {
		return "", "", false
	}
	secret = string(payload[2+idLen : 2+idLen+secLen])
	return deviceID, secret, true
}

type peerSession struct {
	remoteAddr net.Addr
	deviceID   string
	key        []byte
	obfsCfg    *protocol.RTPConfig
	obfsState  *protocol.RTPState
	streamsMu  sync.Mutex
	streams    map[uint32]net.Conn
	lastSeen   atomic.Int64
}

func (ps *peerSession) closeAllStreams() {
	ps.streamsMu.Lock()
	defer ps.streamsMu.Unlock()
	for id, c := range ps.streams {
		_ = c.Close()
		delete(ps.streams, id)
	}
}

// TunnelServer принимает зашифрованные RTP v2 датаграммы от авторизованных устройств
// и проксирует их TCP-потоки через ExitDialer (без root и iptables).
type TunnelServer struct {
	store      *Store
	exitDialer *ExitDialer
	conn       net.PacketConn

	mu            sync.RWMutex
	sessions      map[string]*peerSession // remoteAddr.String() -> session
	activeStreams atomic.Int64
	bytesIn       atomic.Int64
	bytesOut      atomic.Int64

	ctx      context.Context
	cancel   context.CancelFunc
	stopOnce sync.Once
}

// NewTunnelServer создает сервер user-space туннеля для NetTurn Host.
func NewTunnelServer(store *Store, exitDialer *ExitDialer) *TunnelServer {
	return &TunnelServer{
		store:      store,
		exitDialer: exitDialer,
		sessions:   make(map[string]*peerSession),
	}
}

// Start запускает UDP-слушатель (прямой или локальный порт) и цикл обработки пакетов.
func (ts *TunnelServer) Start(ctx context.Context, listenAddr string) error {
	if listenAddr == "" {
		listenAddr = "0.0.0.0:56003"
	}
	pc, err := net.ListenPacket("udp", listenAddr)
	if err != nil {
		return fmt.Errorf("tunnel listen %s: %w", listenAddr, err)
	}
	ts.conn = pc
	ts.ctx, ts.cancel = context.WithCancel(ctx)

	go ts.readLoop()
	go ts.cleanupLoop()
	return nil
}

// Addr возвращает реальный адрес прослушивания UDP-сокета.
func (ts *TunnelServer) Addr() string {
	if ts.conn == nil {
		return ""
	}
	return ts.conn.LocalAddr().String()
}

// Stats возвращает живую телеметрию туннеля (bytesIn, bytesOut, activeStreams).
func (ts *TunnelServer) Stats() (bytesIn, bytesOut, activeStreams int64) {
	return ts.bytesIn.Load(), ts.bytesOut.Load(), ts.activeStreams.Load()
}

func (ts *TunnelServer) readLoop() {
	buf := make([]byte, 4096)
	plainBuf := make([]byte, 4096)

	for {
		select {
		case <-ts.ctx.Done():
			return
		default:
		}

		n, remote, err := ts.conn.ReadFrom(buf)
		if err != nil {
			if ts.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n == 0 {
			continue
		}

		ts.bytesIn.Add(int64(n))
		raw := buf[:n]

		// 1. Пробуем расшифровать ключом уже известной сессии
		ts.mu.RLock()
		sess := ts.sessions[remote.String()]
		ts.mu.RUnlock()

		var decLen int
		if sess != nil {
			decLen, err = protocol.UnwrapPacket(sess.key, raw, plainBuf)
			if err == nil {
				// Проверяем, не было ли устройство отозвано на лету
				if !ts.isDeviceStillActive(sess.deviceID) {
					ts.dropSession(remote.String())
					continue
				}
				sess.lastSeen.Store(time.Now().UnixNano())
				ts.handleDecryptedFrame(sess, plainBuf[:decLen])
				continue
			}
		}

		// 2. Если сессии ещё нет — пробуем ключи активных (неотозванных) устройств из Store.
		sess, decLen = ts.tryAuthenticateNewPeer(remote, raw, plainBuf)
		if sess != nil && decLen > 0 {
			ts.handleDecryptedFrame(sess, plainBuf[:decLen])
		}
	}
}

func (ts *TunnelServer) isDeviceStillActive(deviceID string) bool {
	cfg := ts.store.Config()
	for _, d := range cfg.Devices {
		if d.ID == deviceID && !d.Revoked {
			return true
		}
	}
	return false
}

func (ts *TunnelServer) tryAuthenticateNewPeer(remote net.Addr, raw, plainBuf []byte) (*peerSession, int) {
	cfg := ts.store.Config()
	for _, d := range cfg.Devices {
		if d.Revoked || d.Secret == "" {
			continue
		}
		key, err := crypto.DeriveKey(d.Secret)
		if err != nil {
			continue
		}
		decLen, err := protocol.UnwrapPacket(key, raw, plainBuf)
		if err != nil {
			continue
		}

		// Пакет успешно расшифрован ключом конкретного устройства!
		// Проверяем валидность Auth-фрейма или принимаем авторизованную сессию.
		sess := &peerSession{
			remoteAddr: remote,
			deviceID:   d.ID,
			key:        key,
			obfsCfg:    protocol.NewRTPConfig(protocol.ObfsAudio),
			obfsState:  protocol.NewRTPState(),
			streams:    make(map[uint32]net.Conn),
		}
		sess.lastSeen.Store(time.Now().UnixNano())
		_, _ = ts.store.AuthenticateDevice(d.ID, d.Secret)

		ts.mu.Lock()
		ts.sessions[remote.String()] = sess
		ts.mu.Unlock()
		return sess, decLen
	}
	return nil, 0
}

func (ts *TunnelServer) handleDecryptedFrame(sess *peerSession, frame []byte) {
	fType, streamID, payload, ok := DecodeTunnelFrame(frame)
	if !ok {
		return
	}

	switch fType {
	case FrameTypeAuth:
		devID, secret, ok := DecodeAuthPayload(payload)
		if !ok {
			ts.sendFrame(sess, FrameTypeAuthErr, 0, []byte("invalid_auth_payload"))
			return
		}
		if _, authOK := ts.store.AuthenticateDevice(devID, secret); !authOK {
			ts.sendFrame(sess, FrameTypeAuthErr, 0, []byte("revoked_or_unknown_device"))
			ts.dropSession(sess.remoteAddr.String())
			return
		}
		ts.sendFrame(sess, FrameTypeAuthOK, 0, []byte("OK"))

	case FrameTypePing:
		ts.sendFrame(sess, FrameTypePong, streamID, payload)

	case FrameTypeOpen:
		targetAddr := string(payload)
		go ts.openStream(sess, streamID, targetAddr)

	case FrameTypeData:
		sess.streamsMu.Lock()
		c := sess.streams[streamID]
		sess.streamsMu.Unlock()
		if c != nil && len(payload) > 0 {
			_, err := c.Write(payload)
			if err != nil {
				ts.closeStream(sess, streamID)
			}
		}

	case FrameTypeClose:
		ts.closeStream(sess, streamID)
	}
}

func (ts *TunnelServer) openStream(sess *peerSession, streamID uint32, targetAddr string) {
	dialCtx, cancel := context.WithTimeout(ts.ctx, 10*time.Second)
	defer cancel()

	conn, err := ts.exitDialer.DialContext(dialCtx, "tcp", targetAddr)
	if err != nil {
		ts.sendFrame(sess, FrameTypeOpenErr, streamID, []byte(err.Error()))
		return
	}

	sess.streamsMu.Lock()
	if old, exists := sess.streams[streamID]; exists {
		_ = old.Close()
		ts.activeStreams.Add(-1)
	}
	sess.streams[streamID] = conn
	sess.streamsMu.Unlock()
	ts.activeStreams.Add(1)

	ts.sendFrame(sess, FrameTypeOpenOK, streamID, nil)

	// Читаем ответ из целевого узла и отправляем обратно клиенту в зашифрованном RTP v2.
	buf := make([]byte, MaxChunkSize)
	for {
		n, readErr := conn.Read(buf)
		if n > 0 {
			ts.sendFrame(sess, FrameTypeData, streamID, buf[:n])
		}
		if readErr != nil {
			break
		}
	}

	ts.closeStream(sess, streamID)
	ts.sendFrame(sess, FrameTypeClose, streamID, nil)
}

func (ts *TunnelServer) closeStream(sess *peerSession, streamID uint32) {
	sess.streamsMu.Lock()
	c, exists := sess.streams[streamID]
	if exists {
		delete(sess.streams, streamID)
	}
	sess.streamsMu.Unlock()

	if exists && c != nil {
		_ = c.Close()
		ts.activeStreams.Add(-1)
	}
}

func (ts *TunnelServer) sendFrame(sess *peerSession, frameType byte, streamID uint32, payload []byte) {
	if ts.conn == nil || sess == nil {
		return
	}
	frame := EncodeTunnelFrame(frameType, streamID, payload)
	wire, err := protocol.WrapPacket(sess.key, frame, sess.obfsCfg, sess.obfsState)
	if err != nil {
		return
	}
	n, err := ts.conn.WriteTo(wire, sess.remoteAddr)
	if err == nil {
		ts.bytesOut.Add(int64(n))
	}
}

func (ts *TunnelServer) dropSession(remoteKey string) {
	ts.mu.Lock()
	sess, ok := ts.sessions[remoteKey]
	if ok {
		delete(ts.sessions, remoteKey)
	}
	ts.mu.Unlock()

	if ok && sess != nil {
		sess.streamsMu.Lock()
		n := int64(len(sess.streams))
		sess.streamsMu.Unlock()
		sess.closeAllStreams()
		ts.activeStreams.Add(-n)
	}
}

func (ts *TunnelServer) cleanupLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ts.ctx.Done():
			return
		case now := <-ticker.C:
			cutoff := now.Add(-5 * time.Minute).UnixNano()
			var stale []string
			ts.mu.RLock()
			for k, s := range ts.sessions {
				if s.lastSeen.Load() < cutoff {
					stale = append(stale, k)
				}
			}
			ts.mu.RUnlock()
			for _, k := range stale {
				ts.dropSession(k)
			}
		}
	}
}

// Close останавливает туннельный сервер и закрывает все активные потоки.
func (ts *TunnelServer) Close() {
	ts.stopOnce.Do(func() {
		if ts.cancel != nil {
			ts.cancel()
		}
		if ts.conn != nil {
			_ = ts.conn.Close()
		}
		ts.mu.Lock()
		for k, s := range ts.sessions {
			s.closeAllStreams()
			delete(ts.sessions, k)
		}
		ts.mu.Unlock()
		ts.activeStreams.Store(0)
	})
}

// Keep io imported if needed for future stream helpers.
var _ = io.EOF
