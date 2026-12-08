//go:build linux

package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	containment "pride-plugin-module/host/containment/linux"

	_ "modernc.org/sqlite"
)

func main() {
	configPath := flag.String("config", "/etc/pride/payload-broker.json", "root-owned broker configuration file")
	flag.Parse()
	config, err := containment.LoadPayloadBrokerProcessConfig(*configPath)
	if err != nil {
		log.Fatalf("load payload broker configuration: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := containment.RunSystemdPayloadBroker(ctx, config); err != nil && ctx.Err() == nil {
		log.Fatalf("payload broker stopped: %v", err)
	}
}
