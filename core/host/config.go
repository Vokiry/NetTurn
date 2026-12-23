package host

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Vokiry/NetTurn/core/pairing"
	"github.com/Vokiry/NetTurn/core/relay"
)

const (
	DefaultIPCAddr     = "127.0.0.1:24067"
	DefaultLocalBridge = 24066
)

var (
	ErrDeviceNotFound = errors.New("host: device not found")
)

// ExitMode определяет способ выхода трафика на домашнем ПК (без root и iptables).
type ExitMode string

const (
	// ExitDirect прямой выход через домашнего провайдера (обход мобильных белых списков).
	ExitDirect ExitMode = "direct"
	// ExitUpstream выход через локально запущенный на ПК прокси/VPN (SOCKS5 или HTTP CONNECT).
	ExitUpstream ExitMode = "upstream"
)

// ExitConfig настройки выхода трафика с домашнего хоста.
type ExitConfig struct {
	Mode         ExitMode `json:"mode"`
	UpstreamAddr string   `json:"upstream_addr,omitempty"` // например: 127.0.0.1:10808
	UpstreamType string   `json:"upstream_type,omitempty"` // "socks5" или "http"
}

// Config полная конфигурация NetTurn Host (Linux + Windows).
type Config struct {
	HostName       string                     `json:"host_name"`
	Headless       bool                       `json:"headless"`
	IPCAddr        string                     `json:"ipc_addr"`
	IPCToken       string                     `json:"ipc_token"`
	ListenUDP      string                     `json:"listen_udp,omitempty"` // опциональный локальный UDP/direct порт
	LocalBridgePort int                       `json:"local_bridge_port"`
	Exit           ExitConfig                 `json:"exit"`
	Providers      []relay.ProviderConfig     `json:"providers"`
	Devices        []*pairing.AuthorizedDevice `json:"devices"`
	DNS            string                     `json:"dns,omitempty"`
}

// DefaultConfigPath возвращает кроссплатформенный путь к host.json:
// Linux: ~/.config/netturn/host.json, Windows: %APPDATA%\NetTurn\host.json.
func DefaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("host: resolve user config dir: %w", err)
	}
	return filepath.Join(dir, "NetTurn", "host.json"), nil
}

// DefaultConfig создает базовую конфигурацию домашнего хоста.
func DefaultConfig() *Config {
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "NetTurn-Home"
	}

	tokBytes := make([]byte, 16)
	_, _ = rand.Read(tokBytes)

	return &Config{
		HostName:        hostname,
		Headless:        true,
		IPCAddr:         DefaultIPCAddr,
		IPCToken:        hex.EncodeToString(tokBytes),
		ListenUDP:       "0.0.0.0:56003",
		LocalBridgePort: DefaultLocalBridge,
		Exit: ExitConfig{
			Mode: ExitDirect,
		},
		Providers: []relay.ProviderConfig{
			{
				Kind:     relay.ProviderVKCalls,
				Enabled:  true,
				Priority: 1,
				Links:    []string{},
			},
			{
				Kind:     relay.ProviderTelemost,
				Enabled:  true,
				Priority: 2,
				Links:    []string{},
			},
		},
		Devices: make([]*pairing.AuthorizedDevice, 0),
	}
}

// Store потокобезопасное хранилище конфигурации хоста и списка авторизованных устройств.
type Store struct {
	mu   sync.RWMutex
	path string
	cfg  *Config
}

// LoadOrCreateStore загружает конфиг с диска или создает новый при первом запуске.
func LoadOrCreateStore(path string) (*Store, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}

	s := &Store{path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.cfg = DefaultConfig()
			if saveErr := s.Save(); saveErr != nil {
				return nil, saveErr
			}
			return s, nil
		}
		return nil, fmt.Errorf("host: read config %s: %w", path, err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("host: parse config %s: %w", path, err)
	}
	if cfg.IPCAddr == "" {
		cfg.IPCAddr = DefaultIPCAddr
	}
	if cfg.Exit.Mode == "" {
		cfg.Exit.Mode = ExitDirect
	}
	s.cfg = &cfg
	return s, nil
}

// Save атомарно сохраняет конфигурацию на диск с правами 0600.
func (s *Store) Save() error {
	s.mu.RLock()
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	path := s.path
	s.mu.RUnlock()
	if err != nil {
		return fmt.Errorf("host: marshal config: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("host: mkdir config dir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("host: write temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("host: rename config: %w", err)
	}
	return nil
}

// Path возвращает путь к файлу конфигурации.
func (s *Store) Path() string {
	return s.path
}

// Config возвращает копию текущей конфигурации.
func (s *Store) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := *s.cfg
	cp.Providers = append([]relay.ProviderConfig(nil), s.cfg.Providers...)
	cp.Devices = make([]*pairing.AuthorizedDevice, len(s.cfg.Devices))
	for i, d := range s.cfg.Devices {
		dCopy := *d
		cp.Devices[i] = &dCopy
	}
	return cp
}

// AddDevice создает новое устройство с индивидуальным ключом и сохраняет конфиг.
func (s *Store) AddDevice(name string) (*pairing.AuthorizedDevice, string, error) {
	dev, err := pairing.NewAuthorizedDevice(name)
	if err != nil {
		return nil, "", err
	}

	s.mu.Lock()
	s.cfg.Devices = append(s.cfg.Devices, dev)
	invite := &pairing.InvitePayload{
		Version:    pairing.CurrentVersion,
		HostName:   s.cfg.HostName,
		DeviceID:   dev.ID,
		Secret:     dev.Secret,
		Providers:  append([]relay.ProviderConfig(nil), s.cfg.Providers...),
		DirectPeer: s.cfg.ListenUDP,
	}
	s.mu.Unlock()

	if err := s.Save(); err != nil {
		return nil, "", err
	}

	uri, err := invite.EncodeURI()
	if err != nil {
		return nil, "", err
	}
	return dev, uri, nil
}

// RevokeDevice отзывает доступ конкретного устройства по его ID.
func (s *Store) RevokeDevice(deviceID string) error {
	s.mu.Lock()
	found := false
	for _, d := range s.cfg.Devices {
		if d.ID == deviceID {
			d.Revoked = true
			found = true
			break
		}
	}
	s.mu.Unlock()

	if !found {
		return ErrDeviceNotFound
	}
	return s.Save()
}

// AuthenticateDevice проверяет deviceID + secret и обновляет LastSeen.
func (s *Store) AuthenticateDevice(deviceID, secret string) (*pairing.AuthorizedDevice, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, d := range s.cfg.Devices {
		if d.ID == deviceID && !d.Revoked && d.Secret == secret {
			d.LastSeen = time.Now().UTC()
			cp := *d
			return &cp, true
		}
	}
	return nil, false
}

// UpdateSettings обновляет имя хоста, настройки выхода, UDP-порт и провайдеры (VK Calls, Телемост),
// сохраняя их в host.json.
func (s *Store) UpdateSettings(hostName, listenUDP string, exit ExitConfig, providers []relay.ProviderConfig) error {
	s.mu.Lock()
	if hostName != "" {
		s.cfg.HostName = hostName
	}
	if listenUDP != "" {
		s.cfg.ListenUDP = listenUDP
	}
	if exit.Mode != "" {
		s.cfg.Exit = exit
	}
	if providers != nil {
		s.cfg.Providers = providers
	}
	s.mu.Unlock()
	return s.Save()
}

// BuildInviteURI формирует актуальную ссылку netturn://v1/... для уже добавленного устройства.
func (s *Store) BuildInviteURI(deviceID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, d := range s.cfg.Devices {
		if d.ID == deviceID && !d.Revoked {
			invite := &pairing.InvitePayload{
				Version:    pairing.CurrentVersion,
				HostName:   s.cfg.HostName,
				DeviceID:   d.ID,
				Secret:     d.Secret,
				Providers:  append([]relay.ProviderConfig(nil), s.cfg.Providers...),
				DirectPeer: s.cfg.ListenUDP,
			}
			return invite.EncodeURI()
		}
	}
	return "", ErrDeviceNotFound
}
