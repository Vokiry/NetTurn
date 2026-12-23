package relay

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNoProvidersAvailable = errors.New("relay: no healthy relay providers available")
	ErrInvalidRoomLink      = errors.New("relay: invalid or empty room/call link")
	ErrCredentialsEmpty     = errors.New("relay: provider returned empty TURN credentials")
)

// ProviderKind идентифицирует тип провайдера WebRTC/TURN-инфраструктуры.
type ProviderKind string

const (
	ProviderVKCalls  ProviderKind = "vk-calls"
	ProviderTelemost ProviderKind = "telemost"
	ProviderDirect   ProviderKind = "direct"
)

// Credentials универсальные параметры подключения к TURN-релею любого провайдера.
type Credentials struct {
	Provider   ProviderKind `json:"provider"`
	ServerAddr string       `json:"server_addr"` // host:port
	Username   string       `json:"username"`
	Password   string       `json:"password"`
	RoomID     string       `json:"room_id,omitempty"`
	ExpiresAt  time.Time    `json:"expires_at"`
}

// IsExpired проверяет истечение срока действия креденшелов с запасом 60 секунд.
func (c *Credentials) IsExpired() bool {
	if c == nil || c.ExpiresAt.IsZero() {
		return true
	}
	return time.Now().Add(60 * time.Second).After(c.ExpiresAt)
}

// Capabilities описывает возможности конкретного транспорта.
type Capabilities struct {
	SupportsUDP     bool `json:"supports_udp"`
	SupportsTCP     bool `json:"supports_tcp"`
	AnonymousJoin   bool `json:"anonymous_join"`
	MayRequireAuth  bool `json:"may_require_auth"`
	MayShowCaptcha  bool `json:"may_show_captcha"`
}

// HealthStatus результат проверки доступности провайдера.
type HealthStatus struct {
	Provider  ProviderKind  `json:"provider"`
	Healthy   bool          `json:"healthy"`
	RelayAddr string        `json:"relay_addr,omitempty"`
	Latency   time.Duration `json:"latency"`
	Error     string        `json:"error,omitempty"`
	CheckedAt time.Time     `json:"checked_at"`
}

// ProviderConfig декларативная конфигурация одного провайдера в конфиге хоста/клиента.
type ProviderConfig struct {
	Kind       ProviderKind `json:"kind"`
	Enabled    bool         `json:"enabled"`
	Priority   int          `json:"priority"` // меньше = выше приоритет
	Links      []string     `json:"links,omitempty"`
	SessionID  string       `json:"session_id,omitempty"`  // опциональная cookie (например, для Яндекс Телемост)
	DirectAddr string       `json:"direct_addr,omitempty"` // опционально для ProviderDirect
}

// Provider единый интерфейс для получения TURN-креденшелов из любой WebRTC-платформы.
type Provider interface {
	Kind() ProviderKind
	DisplayName() string
	Capabilities() Capabilities
	FetchCredentials(ctx context.Context) (*Credentials, error)
	HealthCheck(ctx context.Context) HealthStatus
}
