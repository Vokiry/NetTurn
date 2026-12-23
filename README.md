# NetTurn // Home

> **Кроссплатформенный (Linux + Windows) Zero-VPS туннель с headless-демоном, сквозным шифрованием `ChaCha20-Poly1305 AEAD` и нативным Slint UI в дизайн-системе Vokiry `Swiss Obsidian`.**

[![Go](https://img.shields.io/badge/Go-1.23%2B-89dceb?style=flat)](https://go.dev/)
[![Rust + Slint](https://img.shields.io/badge/UI-Slint%20(Rust)-cba6f7?style=flat)](https://slint.dev/)
[![Platforms](https://img.shields.io/badge/Platforms-Linux%20%7C%20Windows-94e2d5?style=flat)](#быстрый-старт)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-a6e3a1.svg)](https://www.gnu.org/licenses/gpl-3.0)

---

## Что умеет NetTurn Home

- **Zero-VPS архитектура (`netturn-host`)**: работает прямо на домашнем ПК (Linux / Windows) в user-space **без `root` и `iptables`**.
- **Headless-режим + локальный IPC API (`127.0.0.1:24067`)**: минимальный фоновый демон (`netturn-host -headless`), защищённый Bearer-токеном из `host.json`.
- **Два режима выхода на хосте**:
  - `direct` — прямой выход через домашнюю сеть;
  - `upstream` — каскад через уже запущенный на ПК `SOCKS5` / `HTTP CONNECT` прокси.
- **Мульти-провайдерный слой `core/relay/`**: приоритетный перебор и автопереключение между транспортами (`VK Calls` → `Яндекс Телемост`).
- **Индивидуальные ключи устройств + Zero-VPS Pairing**: каждое устройство получает собственный `DeviceID` и секрет, передаваемый через компактную ссылку `netturn://v1/...` и QR-код; доступ любого устройства можно отозвать в 1 клик.
- **Нативный Slint Desktop UI (`ui-slint/`)**:
  - Дизайн по брендбуку **Vokiry `Swiss Obsidian` / `Glacial Harmony`** (`0px` углы, `1px`-сетка, Catppuccin Mocha, `Sky #89dceb` + `Mauve #cba6f7`, утопленные `#0b0b13` OLED-панели).
  - Запуск/остановка хоста, живые счётчики трафика (`RX/TX`) и потоков, генерация QR-кода + копирование URI, настройка ссылок VK Calls / Телемост и проверка каналов в реальном времени.
- **CI и авто-релизы**: [`.github/workflows/release.yml`](.github/workflows/release.yml) запускает `go test -race ./...` и автоматически собирает архивы под **Linux (`amd64`)** и **Windows (`amd64`)** с SHA256-суммами после каждого коммита в `main`.

---

## Структура проекта

| Каталог | Назначение |
| :--- | :--- |
| [`cmd/netturn-host`](cmd/netturn-host) | Кроссплатформенный `headless`-демон домашнего хоста (Linux + Windows) |
| [`cmd/netturn-client`](cmd/netturn-client) | Клиент (поддерживает Zero-VPS режим `-invite "netturn://v1/..."` и legacy VPS режим) |
| [`cmd/netturn-server`](cmd/netturn-server) | Опциональный VPS-демон (Linux TUN + NAT) |
| [`ui-slint`](ui-slint) | Нативный Desktop UI на Rust + Slint (`Swiss Obsidian`) |
| [`core/host`](core/host) | Конфигурация `host.json`, user-space `ExitDialer`, мультиплексор туннеля и IPC API |
| [`core/homeclient`](core/homeclient) | Клиентский транспорт по `netturn://v1/...` + локальный Dual SOCKS5/HTTP прокси |
| [`core/relay`](core/relay) | Интерфейс `RelayProvider`, адаптеры `vk-calls` и `telemost`, failover `Manager` |
| [`core/pairing`](core/pairing) | Генерация `AuthorizedDevice`, кодирование/декодирование `netturn://v1/...` |
| [`core/crypto`](core/crypto) / [`core/protocol`](core/protocol) | `HKDF-SHA256`, `ChaCha20-Poly1305 AEAD`, RTP v2 контейнер, `RA`-фрейминг |

---

## Быстрый старт

### 1. Сборка хоста и клиента (Linux / Windows)
```bash
go build -o netturn-host ./cmd/netturn-host
go build -o netturn-client ./cmd/netturn-client
```

### 2. Запуск домашнего хоста и привязка устройства
```bash
# Добавить устройство и получить ссылку netturn://v1/...
./netturn-host -add-device "My Phone"

# Запустить хост в минимальном headless-режиме
./netturn-host -headless
```

Или запустите нативный **Slint UI** (управляет `netturn-host`, рисует QR-код и проверяет каналы):
```bash
cd ui-slint
cargo run --release
```

### 3. Подключение клиента (Zero-VPS, без root)
```bash
./netturn-client -invite "netturn://v1/..." -bridge 127.0.0.1:24066
```
После подключения на `127.0.0.1:24066` поднимается локальный Dual Proxy (**SOCKS5 + HTTP CONNECT**).

---

## Тестирование

```bash
go test -race ./...
cd ui-slint && cargo check
```

---

## Лицензия

Распространяется под лицензией **GNU General Public License v3.0 (GPL v3)**.
