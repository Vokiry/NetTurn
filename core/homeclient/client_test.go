package homeclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/Vokiry/NetTurn/core/host"
)

func TestEndToEndZeroVPSTunnelAndRevocation(t *testing.T) {
	// 1. Поднимаем тестовый целевой HTTP-сервер ("внешний интернет")
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello-through-netturn-home"))
	}))
	defer target.Close()

	// 2. Поднимаем NetTurn Host в headless-режиме на случайных свободных портах
	cfgPath := filepath.Join(t.TempDir(), "host.json")
	store, err := host.LoadOrCreateStore(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateStore: %v", err)
	}
	if err := store.UpdateSettings("Test-Home-PC", "127.0.0.1:0", host.ExitConfig{Mode: host.ExitDirect}, nil); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	// Запускаем хост (IPC на случайном порту через host.json)
	daemon := host.NewDaemon(store)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Подменяем IPC на :0 чтобы не конфликтовать с запущенным хостом
	cfg := store.Config()
	_ = cfg
	tunnel := host.NewTunnelServer(store, host.NewExitDialer(host.ExitConfig{Mode: host.ExitDirect}))
	if err := tunnel.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("tunnel.Start: %v", err)
	}
	defer tunnel.Close()
	_ = daemon

	// 3. Добавляем устройство и получаем Zero-VPS Invite URI (netturn://v1/...)
	dev, inviteURI, err := store.AddDevice("Pixel-Test")
	if err != nil {
		t.Fatalf("AddDevice: %v", err)
	}

	// 4. Подключаемся клиентом по Invite URI
	cli, err := NewFromInvite(inviteURI, tunnel.Addr())
	if err != nil {
		t.Fatalf("NewFromInvite: %v", err)
	}
	if err := cli.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("cli.Start: %v", err)
	}
	defer cli.Close()

	// 5. Выполняем реальный HTTP-запрос через локальный прокси клиента -> E2EE RTP v2 -> Host -> target
	proxyURL, _ := neturl.Parse("http://" + cli.ProxyAddr())
	httpClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
		Timeout: 5 * time.Second,
	}

	resp, err := httpClient.Get(target.URL)
	if err != nil {
		t.Fatalf("HTTP GET through NetTurn tunnel failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if string(body) != "hello-through-netturn-home" {
		t.Fatalf("unexpected response body: got %q", string(body))
	}

	// Проверяем, что живые счётчики трафика на хосте обновились
	inB, outB, _ := tunnel.Stats()
	if inB == 0 || outB == 0 {
		t.Fatalf("expected non-zero tunnel stats, got in=%d out=%d", inB, outB)
	}

	// 6. Отзываем устройство и проверяем, что новое подключение с тем же Invite URI отклоняется
	if err := store.RevokeDevice(dev.ID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}

	cli2, err := NewFromInvite(inviteURI, tunnel.Addr())
	if err != nil {
		t.Fatalf("NewFromInvite (revoked): %v", err)
	}
	revokedCtx, rCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer rCancel()
	if err := cli2.Start(revokedCtx, "127.0.0.1:0"); err == nil {
		cli2.Close()
		t.Fatal("expected revoked device to be rejected by host")
	}
}
