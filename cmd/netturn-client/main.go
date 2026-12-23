package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Vokiry/NetTurn/core"
	"github.com/Vokiry/NetTurn/core/eventbus"
	"github.com/Vokiry/NetTurn/core/homeclient"
	"github.com/Vokiry/NetTurn/core/network"
)

const banner = `
  _   _      _  _____                 
 | \ | | ___| ||_   _|   _ _ __ _ __  
 |  \| |/ _ \ __|| || | | | '__| '_ \ 
 | |\  |  __/ |_ | || |_| | |  | | | |
 |_| \_|\___|\__||_| \__,_|_|  |_| |_|
 Next-Gen VK Calls TURN Media Tunnel
`

func main() {
	inviteFlag := flag.String("invite", "", "Zero-VPS Home Invite URI (netturn://v1/...) — runs rootless local SOCKS5/HTTP proxy")
	bridgeAddrFlag := flag.String("bridge", "127.0.0.1:24066", "Local Dual Proxy address for -invite mode (SOCKS5 + HTTP CONNECT)")
	peerFlag := flag.String("peer", "", "VPS or Home Host address (e.g. 1.2.3.4:56003)")
	passFlag := flag.String("password", "", "Connection password / shared secret (legacy VPS mode)")
	vkLinkFlag := flag.String("vk-link", "", "VK call invite link (legacy VPS mode)")
	workersFlag := flag.Int("workers", 9, "Number of parallel TURN workers (default 9)")
	obfsFlag := flag.String("obfs", "audio", "Obfuscation mode: audio (Opus) or video (VP8)")
	tunFlag := flag.String("tun", "netturn0", "Name of TUN interface (Linux)")
	dnsFlag := flag.String("dns", "", "Preferred DNS server (empty for system DNS)")
	routesFlag := flag.Bool("routes", true, "Automatically apply system routing rules on Linux")
	flag.Parse()

	fmt.Print(banner)

	// Новый режим Zero-VPS Home (Linux + Windows, без root): подключение по netturn://v1/...
	if *inviteFlag != "" {
		cli, err := homeclient.NewFromInvite(*inviteFlag, *peerFlag)
		if err != nil {
			fmt.Printf("\033[31m[!] Ошибка Invite URI:\033[0m %v\n", err)
			os.Exit(1)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := cli.Start(ctx, *bridgeAddrFlag); err != nil {
			fmt.Printf("\033[31m[!] Не удалось подключиться к NetTurn Home:\033[0m %v\n", err)
			os.Exit(1)
		}
		defer cli.Close()
		fmt.Printf("\033[32m[✓]\033[0m Подключено к NetTurn Home Host!\n")
		fmt.Printf("    Локальный SOCKS5 / HTTP прокси: \033[36m%s\033[0m\n", cli.ProxyAddr())
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
		<-sigChan
		fmt.Println("\nОстановка клиента...")
		return
	}

	if *peerFlag == "" || *passFlag == "" || *vkLinkFlag == "" {
		fmt.Println("Usage:")
		fmt.Println("  Zero-VPS Home mode (Linux + Windows, no root):")
		fmt.Println("    netturn-client -invite \"netturn://v1/...\" [-peer host:56003] [-bridge 127.0.0.1:24066]")
		fmt.Println()
		fmt.Println("  Legacy VPS TUN mode (Linux):")
		fmt.Println("    netturn-client -peer <ip:port> -password <pass> -vk-link <link> [options]")
		os.Exit(1)
	}

	cfg := core.DefaultEngineConfig()
	cfg.Peer = *peerFlag
	cfg.Password = *passFlag
	cfg.VKLinks = []string{*vkLinkFlag}
	cfg.Workers = *workersFlag
	cfg.TunName = *tunFlag
	cfg.DNS = *dnsFlag
	if strings.ToLower(*obfsFlag) == "video" {
		cfg.Obfs = core.ObfsVideo
	} else {
		cfg.Obfs = core.ObfsAudio
	}

	bus := eventbus.NewBus()

	// Подписка на этапы Connection Pipeline
	bus.Subscribe("pipeline", func(ev any) {
		step, ok := ev.(core.PipelineStepEvent)
		if !ok {
			return
		}
		var icon string
		switch step.Status {
		case core.PhaseStatusOK:
			icon = "\033[32m[✓]\033[0m"
		case core.PhaseStatusRunning:
			icon = "\033[33m[⋯]\033[0m"
		case core.PhaseStatusFailed:
			icon = "\033[31m[✗]\033[0m"
		default:
			icon = "[ ]"
		}
		fmt.Printf("%s \033[1m%-12s\033[0m %s\n", icon, step.Phase, step.Message)
	})

	// Подписка на обновление метрик в реальном времени
	bus.Subscribe("metrics", func(ev any) {
		m, ok := ev.(core.EngineMetrics)
		if !ok || m.State != core.StateConnected {
			return
		}

		upRateFmt := formatSpeed(m.UploadRateBps)
		downRateFmt := formatSpeed(m.DownloadRateBps)
		uptimeFmt := formatUptime(m.UptimeSeconds)

		fmt.Printf("\r\033[K\033[36m▲ %s\033[0m  \033[32m▼ %s\033[0m | Воркеры: %d/%d | Время: %s",
			upRateFmt, downRateFmt, m.ActiveWorkers, m.TotalWorkers, uptimeFmt)
	})

	engine := core.NewEngine(cfg, bus)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Перехват сигналов завершения (Ctrl+C, SIGTERM)
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	routeMgr := network.NewRouteManager(*tunFlag)

	// Запуск туннеля
	go func() {
		if err := engine.Start(ctx); err != nil {
			fmt.Printf("\n\033[31m[!] Ошибка запуска туннеля:\033[0m %v\n", err)
			cancel()
			return
		}

		if *routesFlag {
			if err := routeMgr.ProtectIP(*peerFlag); err != nil {
				fmt.Printf("\n\033[33m[!] Не удалось защитить маршрут к VPS:\033[0m %v\n", err)
			}
			for _, relayAddr := range engine.RelayAddrs() {
				if err := routeMgr.ProtectIP(relayAddr); err != nil {
					fmt.Printf("\n\033[33m[!] Не удалось защитить маршрут к релею %s:\033[0m %v\n", relayAddr, err)
				}
			}
			if err := routeMgr.EnableTunnelRoutes(); err != nil {
				fmt.Printf("\n\033[33m[!] Предупреждение маршрутизации (требуются права root/cap_net_admin):\033[0m %v\n", err)
			}
		}
	}()

	select {
	case <-sigChan:
		fmt.Println("\n\nПолучен сигнал завершения. Остановка туннеля...")
	case <-ctx.Done():
	}

	if *routesFlag {
		routeMgr.DisableTunnelRoutes()
	}
	engine.Stop()
	fmt.Println("Туннель остановлен. До свидания!")
}

func formatSpeed(bytesPerSec int64) string {
	bitsPerSec := float64(bytesPerSec * 8)
	if bitsPerSec >= 1_000_000 {
		return fmt.Sprintf("%.1f Mbps", bitsPerSec/1_000_000)
	}
	return fmt.Sprintf("%.1f Kbps", bitsPerSec/1_000)
}

func formatUptime(seconds int64) string {
	h := seconds / 3600
	m := (seconds % 3600) / 60
	s := seconds % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}
