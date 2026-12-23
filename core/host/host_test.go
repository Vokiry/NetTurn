package host

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Vokiry/NetTurn/core/bridge"
	"github.com/Vokiry/NetTurn/core/pairing"
)

func TestStoreDeviceLifecycle(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "host.json")
	store, err := LoadOrCreateStore(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateStore failed: %v", err)
	}

	dev, uri, err := store.AddDevice("iPhone 15")
	if err != nil {
		t.Fatalf("AddDevice failed: %v", err)
	}

	decoded, err := pairing.DecodeURI(uri)
	if err != nil {
		t.Fatalf("DecodeURI failed: %v", err)
	}
	if decoded.DeviceID != dev.ID || decoded.Secret != dev.Secret {
		t.Fatalf("invite mismatch: %+v", decoded)
	}

	if _, ok := store.AuthenticateDevice(dev.ID, dev.Secret); !ok {
		t.Fatal("expected device auth to succeed")
	}

	if err := store.RevokeDevice(dev.ID); err != nil {
		t.Fatalf("RevokeDevice failed: %v", err)
	}

	if _, ok := store.AuthenticateDevice(dev.ID, dev.Secret); ok {
		t.Fatal("expected revoked device auth to fail")
	}

	// Проверяем персистентность после перезагрузки конфига.
	reloaded, err := LoadOrCreateStore(cfgPath)
	if err != nil {
		t.Fatalf("reload store failed: %v", err)
	}
	if _, ok := reloaded.AuthenticateDevice(dev.ID, dev.Secret); ok {
		t.Fatal("expected revoked status to persist across reloads")
	}
}

func TestDaemonIPCControlAPI(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "host.json")
	store, err := LoadOrCreateStore(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateStore: %v", err)
	}
	store.mu.Lock()
	store.cfg.IPCAddr = "127.0.0.1:0"
	store.cfg.ListenUDP = "127.0.0.1:0"
	store.mu.Unlock()
	_ = store.Save()

	d := NewDaemon(store)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Daemon.Start: %v", err)
	}
	defer d.Stop()

	baseURL := "http://" + d.IPCAddr()
	token := store.Config().IPCToken

	// 1. Без токена должен вернуться 401
	resp, err := http.Get(baseURL + "/api/v1/status")
	if err != nil {
		t.Fatalf("GET status: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// 2. Добавление устройства через IPC
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/devices", bytes.NewBufferString(`{"name":"Android Phone"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST devices: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var addResp struct {
		InviteURI string `json:"invite_uri"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&addResp); err != nil {
		t.Fatalf("decode addResp: %v", err)
	}
	if _, err := pairing.DecodeURI(addResp.InviteURI); err != nil {
		t.Fatalf("invalid invite URI returned by IPC: %v", err)
	}
}

func TestExitDialerViaUpstreamSOCKS5(t *testing.T) {
	// Поднимаем тестовый echo-сервер
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Поднимаем локальный DualProxy (SOCKS5 + HTTP CONNECT) как upstream
	proxy := bridge.NewDualProxy(0)
	// Используем случайный свободный порт
	tmpLn, _ := net.Listen("tcp", "127.0.0.1:0")
	port := tmpLn.Addr().(*net.TCPAddr).Port
	_ = tmpLn.Close()

	proxy = bridge.NewDualProxy(port)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := proxy.Start(ctx); err != nil {
		t.Fatalf("proxy start: %v", err)
	}
	defer proxy.Close()

	for _, proto := range []string{"socks5", "http"} {
		dialer := NewExitDialer(ExitConfig{
			Mode:         ExitUpstream,
			UpstreamAddr: proxy.Addr().String(),
			UpstreamType: proto,
		})
		conn, err := dialer.DialContext(ctx, "tcp", echoLn.Addr().String())
		if err != nil {
			t.Fatalf("ExitDialer (%s) failed: %v", proto, err)
		}
		msg := "hello-" + proto
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Write([]byte(msg)); err != nil {
			conn.Close()
			t.Fatalf("write (%s): %v", proto, err)
		}
		buf := make([]byte, len(msg))
		if _, err := io.ReadFull(conn, buf); err != nil {
			conn.Close()
			t.Fatalf("read (%s): %v", proto, err)
		}
		conn.Close()
		if string(buf) != msg {
			t.Fatalf("echo mismatch (%s): got %q, want %q", proto, string(buf), msg)
		}
	}
}
