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
	"pride-plugin-module/startup"

	_ "modernc.org/sqlite"
)

type hostRecoveryLock struct {
	path string
}

func (l hostRecoveryLock) Acquire(ctx context.Context) (func() error, error) {
	lock, err := startup.AcquireRecoveryLock(ctx, l.path)
	if err != nil {
		return nil, err
	}
	return lock.Close, nil
}

func main() {
	configPath := flag.String("config", "/etc/pride/payload-recovery.json", "root-owned recovery configuration file")
	flag.Parse()
	config, err := containment.LoadPayloadBrokerRecoveryProcessConfig(*configPath)
	if err != nil {
		log.Fatalf("load payload recovery configuration: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := containment.RunSystemdPayloadBrokerOwnerDeathRecovery(ctx, config, hostRecoveryLock{path: config.LockPath}); err != nil && ctx.Err() == nil {
		log.Fatalf("payload owner-death recovery failed: %v", err)
	}
}
