package rawtun

import (
	"io"
)

// TunDevice абстрагирует виртуальный сетевой интерфейс для кроссплатформенной работы.
type TunDevice interface {
	io.ReadWriteCloser
	MTU() int
	Name() string
}

// ConfigurableTun расширяет TunDevice методом настройки IP-адреса и поднятия интерфейса.
type ConfigurableTun interface {
	TunDevice
	Configure(ipStr string) error
}
