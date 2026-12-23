package main

import (
	"context"
	"fmt"
	"sync"

	"github.com/Vokiry/NetTurn/core"
	"github.com/Vokiry/NetTurn/core/eventbus"
	"github.com/Vokiry/NetTurn/core/host"
	"github.com/Vokiry/NetTurn/core/network"
	"github.com/Vokiry/NetTurn/core/pairing"
	"github.com/Vokiry/NetTurn/core/vk"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App представляет собой основной мост между UI (React/TS) и ядром туннеля Go.
type App struct {
	ctx        context.Context
	engine     *core.Engine
	bus        *eventbus.Bus
	routeMgr   *network.RouteManager
	hostStore  *host.Store
	hostDaemon *host.Daemon
	config     core.EngineConfig
	mu         sync.Mutex
	isStarted  bool
}

// NewApp инициализирует приложение.
func NewApp() *App {
	bus := eventbus.NewBus()
	cfg := core.DefaultEngineConfig()

	return &App{
		bus:    bus,
		config: cfg,
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	// Проброс событий конвейера (Connection Pipeline) в React фронтенд
	a.bus.Subscribe("pipeline", func(ev any) {
		wailsruntime.EventsEmit(a.ctx, "pipeline_step", ev)
	})

	// Проброс секундных метрик скорости и состояния в React фронтенд
	a.bus.Subscribe("metrics", func(ev any) {
		wailsruntime.EventsEmit(a.ctx, "metrics_update", ev)
	})

	// Проброс смены статуса
	a.bus.Subscribe("state", func(ev any) {
		wailsruntime.EventsEmit(a.ctx, "state_change", ev)
	})
}

func (a *App) shutdown(ctx context.Context) {
	a.StopTunnel()
	a.StopHostDaemon()
}

// StartHostDaemon запускает встроенный Zero-VPS NetTurn Host (Linux + Windows).
func (a *App) StartHostDaemon() (host.Status, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.hostStore == nil {
		st, err := host.LoadOrCreateStore("")
		if err != nil {
			return host.Status{}, err
		}
		a.hostStore = st
	}
	if a.hostDaemon == nil {
		a.hostDaemon = host.NewDaemon(a.hostStore)
	}
	if err := a.hostDaemon.Start(context.Background()); err != nil {
		return host.Status{}, err
	}
	return a.hostDaemon.Status(), nil
}

// StopHostDaemon останавливает встроенный NetTurn Host.
func (a *App) StopHostDaemon() {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.hostDaemon != nil {
		a.hostDaemon.Stop()
		a.hostDaemon = nil
	}
}

// GetHostStatus возвращает статус домашнего хоста для UI.
func (a *App) GetHostStatus() host.Status {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.hostDaemon != nil {
		return a.hostDaemon.Status()
	}
	return host.Status{Running: false}
}

// PairDeviceResult возвращается в UI при привязке нового телефона.
type PairDeviceResult struct {
	Device    *pairing.AuthorizedDevice `json:"device"`
	InviteURI string                    `json:"invite_uri"`
}

// AddAuthorizedDevice добавляет новое устройство и возвращает netturn:// URI для QR-кода.
func (a *App) AddAuthorizedDevice(name string) (*PairDeviceResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.hostStore == nil {
		st, err := host.LoadOrCreateStore("")
		if err != nil {
			return nil, err
		}
		a.hostStore = st
	}
	dev, uri, err := a.hostStore.AddDevice(name)
	if err != nil {
		return nil, err
	}
	return &PairDeviceResult{Device: dev, InviteURI: uri}, nil
}

// RevokeAuthorizedDevice отзывает доступ конкретного устройства.
func (a *App) RevokeAuthorizedDevice(deviceID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.hostStore == nil {
		st, err := host.LoadOrCreateStore("")
		if err != nil {
			return err
		}
		a.hostStore = st
	}
	return a.hostStore.RevokeDevice(deviceID)
}

// GetDefaultConfig возвращает конфигурацию по умолчанию.
func (a *App) GetDefaultConfig() core.EngineConfig {
	return a.config
}

// StartTunnel запускает туннель с переданными из UI настройками.
func (a *App) StartTunnel(cfg core.EngineConfig) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.isStarted {
		return fmt.Errorf("tunnel is already running")
	}

	a.config = cfg
	a.engine = core.NewEngine(cfg, a.bus)
	a.routeMgr = network.NewRouteManager(cfg.TunName)

	go func() {
		if err := a.engine.Start(context.Background()); err != nil {
			wailsruntime.EventsEmit(a.ctx, "tunnel_error", err.Error())
			a.mu.Lock()
			a.isStarted = false
			a.mu.Unlock()
			return
		}

		if cfg.EnableRouting {
			_ = a.routeMgr.ProtectIP(cfg.Peer)
			for _, relayAddr := range a.engine.RelayAddrs() {
				_ = a.routeMgr.ProtectIP(relayAddr)
			}
			if rErr := a.routeMgr.EnableTunnelRoutes(); rErr != nil {
				wailsruntime.EventsEmit(a.ctx, "tunnel_error", fmt.Sprintf("routing error: %v", rErr))
			}
		}
	}()

	a.isStarted = true
	return nil
}

// StopTunnel останавливает активный туннель и сбрасывает сетевые маршруты.
func (a *App) StopTunnel() {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.isStarted {
		return
	}

	if a.routeMgr != nil {
		a.routeMgr.DisableTunnelRoutes()
	}
	if a.engine != nil {
		a.engine.Stop()
	}

	a.isStarted = false
	wailsruntime.EventsEmit(a.ctx, "state_change", core.StateDisconnected)
}

// GetMetrics возвращает текущие метрики туннеля.
func (a *App) GetMetrics() core.EngineMetrics {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.engine != nil {
		return a.engine.Metrics()
	}
	return core.EngineMetrics{
		State: core.StateDisconnected,
	}
}

// CheckCallHealth проверяет валидность ссылки на звонок без запуска полного туннеля.
func (a *App) CheckCallHealth(link string) (string, error) {
	client := vk.NewHTTPClient("", vk.DefaultBrowserProfile())
	creds, err := vk.FetchTurnCredentials(context.Background(), client, link)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Звонок активен. Релей: %s", creds.ServerAddr), nil
}
