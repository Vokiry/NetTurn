//go:build !linux

package network

import (
	"encoding/binary"
	"errors"
	"net"
	"strings"
)

var (
	ErrNoDefaultGateway = errors.New("network: default physical gateway not found")
	ErrRoutingNotImpl   = errors.New("network: system route management is not implemented on this OS yet")
)

// GatewayInfo содержит параметры физического шлюза по умолчанию.
type GatewayInfo struct {
	Interface string
	GatewayIP net.IP
}

// FindPhysicalDefaultGateway возвращает заглушку на не-Linux платформах.
func FindPhysicalDefaultGateway() (*GatewayInfo, error) {
	return nil, ErrRoutingNotImpl
}

// RouteManager заглушка для кроссплатформенной сборки (Windows/macOS).
type RouteManager struct {
	tunName string
}

func NewRouteManager(tunName string) *RouteManager {
	return &RouteManager{tunName: tunName}
}

func (m *RouteManager) ProtectIP(ip string) error {
	return ErrRoutingNotImpl
}

func (m *RouteManager) EnableTunnelRoutes() error {
	return ErrRoutingNotImpl
}

func (m *RouteManager) DisableTunnelRoutes() {}

// ParseIPv4 parses a dotted-decimal IPv4 address into uint32 big-endian.
func ParseIPv4(ipStr string) (uint32, error) {
	ip := net.ParseIP(strings.TrimSpace(ipStr)).To4()
	if ip == nil {
		return 0, errors.New("invalid IPv4 address")
	}
	return binary.BigEndian.Uint32(ip), nil
}
