package relay

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

type providerEntry struct {
	provider   Provider
	priority   int
	failures   int
	cooldownTo time.Time
}

// Manager управляет несколькими RelayProvider с приоритетами и автоматическим переключением (failover).
type Manager struct {
	mu          sync.Mutex
	entries     []*providerEntry
	activeKind  ProviderKind
	cooldownTTL time.Duration
	maxFailures int
}

// NewManager создает менеджер провайдеров.
func NewManager() *Manager {
	return &Manager{
		cooldownTTL: 2 * time.Minute,
		maxFailures: 2,
	}
}

// Register регистрирует провайдер с заданным приоритетом (меньшее значение = выше приоритет).
func (m *Manager) Register(p Provider, priority int) {
	if p == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	m.entries = append(m.entries, &providerEntry{
		provider: p,
		priority: priority,
	})
	sort.SliceStable(m.entries, func(i, j int) bool {
		return m.entries[i].priority < m.entries[j].priority
	})
}

// NewManagerFromConfigs собирает менеджер провайдеров из списка декларативных конфигураций.
func NewManagerFromConfigs(configs []ProviderConfig, dnsServer string) *Manager {
	m := NewManager()
	for _, cfg := range configs {
		if !cfg.Enabled {
			continue
		}
		switch cfg.Kind {
		case ProviderVKCalls:
			if len(cfg.Links) > 0 {
				m.Register(NewVKProvider(cfg.Links, dnsServer), cfg.Priority)
			}
		case ProviderTelemost:
			if len(cfg.Links) > 0 {
				m.Register(NewTelemostProvider(cfg.Links, cfg.SessionID), cfg.Priority)
			}
		}
	}
	return m
}

// FetchCredentials перебирает провайдеры по приоритету, автоматически переключаясь на резервный при ошибке.
func (m *Manager) FetchCredentials(ctx context.Context) (*Credentials, error) {
	m.mu.Lock()
	if len(m.entries) == 0 {
		m.mu.Unlock()
		return nil, ErrNoProvidersAvailable
	}
	snapshot := make([]*providerEntry, len(m.entries))
	copy(snapshot, m.entries)
	m.mu.Unlock()

	now := time.Now()
	var lastErr error

	// Сначала пробуем провайдеры вне cooldown, затем при полном отказе — все оставшиеся.
	for pass := 0; pass < 2; pass++ {
		for _, entry := range snapshot {
			m.mu.Lock()
			inCooldown := now.Before(entry.cooldownTo)
			m.mu.Unlock()

			if pass == 0 && inCooldown {
				continue
			}
			if pass == 1 && !inCooldown {
				continue
			}

			creds, err := entry.provider.FetchCredentials(ctx)
			if err == nil && creds != nil && creds.ServerAddr != "" {
				m.mu.Lock()
				entry.failures = 0
				entry.cooldownTo = time.Time{}
				m.activeKind = entry.provider.Kind()
				m.mu.Unlock()
				return creds, nil
			}

			lastErr = err
			m.mu.Lock()
			entry.failures++
			if entry.failures >= m.maxFailures {
				entry.cooldownTo = time.Now().Add(m.cooldownTTL)
			}
			m.mu.Unlock()
		}
	}

	if lastErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoProvidersAvailable, lastErr)
	}
	return nil, ErrNoProvidersAvailable
}

// ActiveProvider возвращает тип последнего успешно сработавшего провайдера.
func (m *Manager) ActiveProvider() ProviderKind {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeKind
}

// CheckAll проверяет доступность всех зарегистрированных провайдеров.
func (m *Manager) CheckAll(ctx context.Context) []HealthStatus {
	m.mu.Lock()
	snapshot := make([]*providerEntry, len(m.entries))
	copy(snapshot, m.entries)
	m.mu.Unlock()

	results := make([]HealthStatus, 0, len(snapshot))
	for _, e := range snapshot {
		results = append(results, e.provider.HealthCheck(ctx))
	}
	return results
}
