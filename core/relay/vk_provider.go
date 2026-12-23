package relay

import (
	"context"
	"fmt"
	"time"

	"github.com/Vokiry/NetTurn/core/vk"
)

// VKProvider адаптер существующего пула VK Calls под общий интерфейс relay.Provider.
type VKProvider struct {
	pool *vk.CallPool
}

// NewVKProvider создает провайдер VK Calls с пулом ссылок и опциональным кастомным DNS.
func NewVKProvider(links []string, dnsServer string) *VKProvider {
	client := vk.NewHTTPClient(dnsServer, vk.DefaultBrowserProfile())
	return &VKProvider{
		pool: vk.NewCallPool(client, links),
	}
}

func (p *VKProvider) Kind() ProviderKind {
	return ProviderVKCalls
}

func (p *VKProvider) DisplayName() string {
	return "VK Calls (OKCDN)"
}

func (p *VKProvider) Capabilities() Capabilities {
	return Capabilities{
		SupportsUDP:    true,
		SupportsTCP:    true,
		AnonymousJoin:  true,
		MayRequireAuth: false,
		MayShowCaptcha: true,
	}
}

func (p *VKProvider) FetchCredentials(ctx context.Context) (*Credentials, error) {
	c, err := p.pool.GetTurnCredentials(ctx)
	if err != nil {
		return nil, fmt.Errorf("vk-calls: %w", err)
	}
	return &Credentials{
		Provider:   ProviderVKCalls,
		ServerAddr: c.ServerAddr,
		Username:   c.Username,
		Password:   c.Password,
		RoomID:     c.Link,
		ExpiresAt:  c.ExpiresAt,
	}, nil
}

func (p *VKProvider) HealthCheck(ctx context.Context) HealthStatus {
	start := time.Now()
	creds, err := p.FetchCredentials(ctx)
	status := HealthStatus{
		Provider:  ProviderVKCalls,
		Latency:   time.Since(start),
		CheckedAt: time.Now(),
	}
	if err != nil {
		status.Healthy = false
		status.Error = err.Error()
		return status
	}
	status.Healthy = true
	status.RelayAddr = creds.ServerAddr
	return status
}
