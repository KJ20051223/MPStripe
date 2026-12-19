package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"mpstripe/pkg/client"
)

func main() {
	cfgPath := flag.String("c", "config.json", "path to mpstripe client config")
	flag.Parse()
	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		log.Fatalf("read config %s: %v", *cfgPath, err)
	}
	var cfg client.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		log.Fatalf("parse config: %v", err)
	}
	cl, err := client.New(cfg)
	if err != nil {
		log.Fatalf("init client: %v", err)
	}
	if err := cl.Start(); err != nil {
		log.Fatalf("start client: %v", err)
	}
	log.Printf("[mpstripe] client running (%d relays, %d forwards)", len(cfg.Relays), len(cfg.Forwards))
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	cl.Stop()
}
