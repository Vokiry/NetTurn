package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Vokiry/NetTurn/core/host"
)

func main() {
	configFlag := flag.String("config", "", "Path to host.json (default: OS user config directory)")
	headlessFlag := flag.Bool("headless", true, "Run minimal background headless daemon without interactive prompts")
	addDeviceFlag := flag.String("add-device", "", "Add a new authorized device by name and print its netturn:// invite URI")
	revokeDeviceFlag := flag.String("revoke-device", "", "Revoke access for a device ID")
	listDevicesFlag := flag.Bool("list-devices", false, "List all configured devices and exit")
	printConfigPath := flag.Bool("config-path", false, "Print resolved config path and exit")
	flag.Parse()

	store, err := host.LoadOrCreateStore(*configFlag)
	if err != nil {
		log.Fatalf("[NetTurn Host] Failed to load config: %v", err)
	}

	if *printConfigPath {
		fmt.Println(store.Path())
		return
	}

	if *addDeviceFlag != "" {
		dev, uri, err := store.AddDevice(*addDeviceFlag)
		if err != nil {
			log.Fatalf("[NetTurn Host] Add device failed: %v", err)
		}
		fmt.Printf("Device added: %s (%s)\n", dev.Name, dev.ID)
		fmt.Printf("Invite URI (QR): %s\n", uri)
		return
	}

	if *revokeDeviceFlag != "" {
		if err := store.RevokeDevice(*revokeDeviceFlag); err != nil {
			log.Fatalf("[NetTurn Host] Revoke failed: %v", err)
		}
		fmt.Printf("Device revoked: %s\n", *revokeDeviceFlag)
		return
	}

	if *listDevicesFlag {
		cfg := store.Config()
		out, _ := json.MarshalIndent(cfg.Devices, "", "  ")
		fmt.Println(string(out))
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	daemon := host.NewDaemon(store)
	if err := daemon.Start(ctx); err != nil {
		log.Fatalf("[NetTurn Host] Failed to start daemon: %v", err)
	}
	defer daemon.Stop()

	cfg := store.Config()
	if *headlessFlag {
		log.Printf("[NetTurn Host] Running in headless mode | Host: %s | Exit: %s | IPC: http://%s | Config: %s",
			cfg.HostName, cfg.Exit.Mode, daemon.IPCAddr(), store.Path())
	} else {
		fmt.Printf("NetTurn Home Host (%s) started.\n", cfg.HostName)
		fmt.Printf("  Config : %s\n", store.Path())
		fmt.Printf("  Exit   : %s\n", cfg.Exit.Mode)
		fmt.Printf("  IPC API: http://%s\n", daemon.IPCAddr())
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	<-sigChan

	log.Println("[NetTurn Host] Shutting down...")
}
