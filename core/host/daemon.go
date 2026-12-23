package host

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Vokiry/NetTurn/core/pairing"
	"github.com/Vokiry/NetTurn/core/relay"
)

// Status снимок состояния headless-демона NetTurn Host для GUI / CLI.
type Status struct {
	Running        bool                 `json:"running"`
	HostName       string               `json:"host_name"`
	Headless       bool                 `json:"headless"`
	ExitMode       ExitMode             `json:"exit_mode"`
	UpstreamAddr   string               `json:"upstream_addr,omitempty"`
	ActiveProvider relay.ProviderKind   `json:"active_provider,omitempty"`
	ActiveRelay    string               `json:"active_relay,omitempty"`
	TunnelAddr     string               `json:"tunnel_addr,omitempty"`
	DeviceCount    int                  `json:"device_count"`
	ActiveStreams  int64                `json:"active_streams"`
	BytesIn        int64                `json:"bytes_in"`
	BytesOut       int64                `json:"bytes_out"`
	UptimeSeconds  int64                `json:"uptime_seconds"`
	IPCAddr        string               `json:"ipc_addr"`
	LastError      string               `json:"last_error,omitempty"`
	Providers      []relay.HealthStatus `json:"providers,omitempty"`
}

// Daemon минимальный фоновый контроллер NetTurn Host (Linux + Windows).
// Управляет провайдерами релеев, списком устройств, user-space туннелем и локальным IPC API.
type Daemon struct {
	store      *Store
	relayMgr   *relay.Manager
	exitDialer *ExitDialer
	tunnel     *TunnelServer

	ipcServer *http.Server
	ipcLn     net.Listener

	mu          sync.RWMutex
	running     atomic.Bool
	startTime   time.Time
	activeRelay string
	lastErr     string
	ctx         context.Context
	cancel      context.CancelFunc
	stopOnce    sync.Once
}

// NewDaemon создает экземпляр headless-демона на базе Store.
func NewDaemon(store *Store) *Daemon {
	cfg := store.Config()
	exitDialer := NewExitDialer(cfg.Exit)
	return &Daemon{
		store:      store,
		relayMgr:   relay.NewManagerFromConfigs(cfg.Providers, cfg.DNS),
		exitDialer: exitDialer,
		tunnel:     NewTunnelServer(store, exitDialer),
	}
}

// Start запускает user-space туннель, локальный IPC API и фоновый контроллер релей-провайдеров.
func (d *Daemon) Start(ctx context.Context) error {
	if d.running.Swap(true) {
		return nil
	}
	d.ctx, d.cancel = context.WithCancel(ctx)
	d.startTime = time.Now()

	cfg := d.store.Config()
	listenUDP := cfg.ListenUDP
	if listenUDP == "" {
		listenUDP = "0.0.0.0:56003"
	}
	if err := d.tunnel.Start(d.ctx, listenUDP); err != nil {
		d.running.Store(false)
		return err
	}

	if err := d.startIPC(cfg.IPCAddr, cfg.IPCToken); err != nil {
		d.tunnel.Close()
		d.running.Store(false)
		return err
	}

	go d.relayKeepaliveLoop()
	return nil
}

// TunnelAddr возвращает реальный адрес UDP-туннеля хоста.
func (d *Daemon) TunnelAddr() string {
	if d.tunnel != nil {
		return d.tunnel.Addr()
	}
	return ""
}

func (d *Daemon) relayKeepaliveLoop() {
	// Первичная попытка получить креденшелы от доступного провайдера (VK / Телемост).
	d.refreshRelay()

	ticker := time.NewTicker(4 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
			d.refreshRelay()
		}
	}
}

func (d *Daemon) refreshRelay() {
	ctx, cancel := context.WithTimeout(d.ctx, 15*time.Second)
	defer cancel()

	creds, err := d.relayMgr.FetchCredentials(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.lastErr = err.Error()
		return
	}
	d.activeRelay = creds.ServerAddr
	d.lastErr = ""
}

// ExitDialer возвращает user-space диалер для исходящего трафика.
func (d *Daemon) ExitDialer() *ExitDialer {
	return d.exitDialer
}

// IPCAddr возвращает реальный адрес прослушивания локального IPC API.
func (d *Daemon) IPCAddr() string {
	if d.ipcLn != nil {
		return d.ipcLn.Addr().String()
	}
	return d.store.Config().IPCAddr
}

// Status возвращает текущее состояние хоста.
func (d *Daemon) Status() Status {
	cfg := d.store.Config()
	d.mu.RLock()
	activeRelay := d.activeRelay
	lastErr := d.lastErr
	d.mu.RUnlock()

	activeDevices := 0
	for _, dev := range cfg.Devices {
		if !dev.Revoked {
			activeDevices++
		}
	}

	uptime := int64(0)
	if d.running.Load() {
		uptime = int64(time.Since(d.startTime).Seconds())
	}

	var bytesIn, bytesOut, activeStreams int64
	if d.tunnel != nil {
		bytesIn, bytesOut, activeStreams = d.tunnel.Stats()
	}

	return Status{
		Running:        d.running.Load(),
		HostName:       cfg.HostName,
		Headless:       cfg.Headless,
		ExitMode:       cfg.Exit.Mode,
		UpstreamAddr:   cfg.Exit.UpstreamAddr,
		ActiveProvider: d.relayMgr.ActiveProvider(),
		ActiveRelay:    activeRelay,
		TunnelAddr:     d.TunnelAddr(),
		DeviceCount:    activeDevices,
		ActiveStreams:  activeStreams,
		BytesIn:        bytesIn,
		BytesOut:       bytesOut,
		UptimeSeconds:  uptime,
		IPCAddr:        d.IPCAddr(),
		LastError:      lastErr,
	}
}

func (d *Daemon) startIPC(addr, token string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("host ipc listen %s: %w", addr, err)
	}
	d.ipcLn = ln

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/status", d.authMiddleware(token, d.handleStatus))
	mux.HandleFunc("/api/v1/config", d.authMiddleware(token, d.handleConfig))
	mux.HandleFunc("/api/v1/devices", d.authMiddleware(token, d.handleDevices))
	mux.HandleFunc("/api/v1/devices/revoke", d.authMiddleware(token, d.handleRevokeDevice))
	mux.HandleFunc("/api/v1/providers/health", d.authMiddleware(token, d.handleProviderHealth))

	d.ipcServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		_ = d.ipcServer.Serve(ln)
	}()
	return nil
}

func (d *Daemon) authMiddleware(token string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if got != token {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		next(w, r)
	}
}

func (d *Daemon) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg := d.store.Config()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"host_name":  cfg.HostName,
			"listen_udp": cfg.ListenUDP,
			"exit":       cfg.Exit,
			"providers":  cfg.Providers,
		})
	case http.MethodPost:
		var body struct {
			HostName  string                 `json:"host_name"`
			ListenUDP string                 `json:"listen_udp"`
			Exit      ExitConfig             `json:"exit"`
			Providers []relay.ProviderConfig `json:"providers"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		if err := d.store.UpdateSettings(body.HostName, body.ListenUDP, body.Exit, body.Providers); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusInternalServerError)
			return
		}
		// Горячее обновление ExitDialer и RelayManager без перезапуска демона
		cfg := d.store.Config()
		newExit := NewExitDialer(cfg.Exit)
		d.mu.Lock()
		d.exitDialer = newExit
		d.relayMgr = relay.NewManagerFromConfigs(cfg.Providers, cfg.DNS)
		if d.tunnel != nil {
			d.tunnel.exitDialer = newExit
		}
		d.mu.Unlock()
		go d.refreshRelay()
		_ = json.NewEncoder(w).Encode(map[string]any{"saved": true})
	default:
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

func (d *Daemon) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	_ = json.NewEncoder(w).Encode(d.Status())
}

func (d *Daemon) handleDevices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg := d.store.Config()
		// Не отдаем сырые секреты в общем списке устройств.
		type publicDevice struct {
			ID        string    `json:"id"`
			Name      string    `json:"name"`
			KeyID     string    `json:"key_id"`
			CreatedAt time.Time `json:"created_at"`
			LastSeen  time.Time `json:"last_seen,omitempty"`
			Revoked   bool      `json:"revoked"`
		}
		list := make([]publicDevice, 0, len(cfg.Devices))
		for _, dev := range cfg.Devices {
			list = append(list, publicDevice{
				ID:        dev.ID,
				Name:      dev.Name,
				KeyID:     dev.KeyID,
				CreatedAt: dev.CreatedAt,
				LastSeen:  dev.LastSeen,
				Revoked:   dev.Revoked,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": list})

	case http.MethodPost:
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		dev, uri, err := d.store.AddDevice(body.Name)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device": struct {
				ID    string `json:"id"`
				Name  string `json:"name"`
				KeyID string `json:"key_id"`
			}{ID: dev.ID, Name: dev.Name, KeyID: dev.KeyID},
			"invite_uri": uri,
		})

	default:
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

func (d *Daemon) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.DeviceID == "" {
		http.Error(w, `{"error":"device_id is required"}`, http.StatusBadRequest)
		return
	}
	if err := d.store.RevokeDevice(body.DeviceID); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"revoked": true, "device_id": body.DeviceID})
}

func (d *Daemon) handleProviderHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	results := d.relayMgr.CheckAll(ctx)
	_ = json.NewEncoder(w).Encode(map[string]any{"providers": results})
}

// Stop корректно завершает работу демона, туннеля и закрывает IPC-сервер.
func (d *Daemon) Stop() {
	d.stopOnce.Do(func() {
		d.running.Store(false)
		if d.cancel != nil {
			d.cancel()
		}
		if d.tunnel != nil {
			d.tunnel.Close()
		}
		if d.ipcServer != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = d.ipcServer.Shutdown(ctx)
			cancel()
		}
	})
}

// Unused import safeguard for pairing types in callers.
var _ *pairing.AuthorizedDevice
