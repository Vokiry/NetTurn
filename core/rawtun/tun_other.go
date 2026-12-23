//go:build !linux || android

package rawtun

import "errors"

var ErrPlatformTunUnsupported = errors.New("tun: native TUN creation is not implemented on this OS yet (use user-space proxy mode or Android VpnService fd)")

// CreatePlatformTun возвращает ошибку на платформах без нативного TUN драйвера (Windows/macOS в текущем MVP).
func CreatePlatformTun(name string, mtu int) (ConfigurableTun, error) {
	return nil, ErrPlatformTunUnsupported
}
