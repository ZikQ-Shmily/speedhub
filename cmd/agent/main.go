package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"openwrt-speedhub/internal/agent"
)

func main() {
	configPath := flag.String("config", agent.DefaultConfigPath(), "Agent config file path (UCI on OpenWrt or INI on Linux)")
	enrollMode := flag.Bool("enroll", false, "Register this Linux/OpenWrt node and save credentials")
	serverURL := flag.String("server", "", "Management server URL (for --enroll)")
	token := flag.String("token", "", "Enrollment token (for --enroll)")
	name := flag.String("name", "", "Node display name (for --enroll)")
	groupName := flag.String("group", "默认分组", "Node group name (for --enroll)")
	showVersion := flag.Bool("version", false, "Print agent version")
	flag.Parse()

	if *showVersion {
		fmt.Printf("speedhub-agent %s (%s)\n", agent.AgentVersion, agent.ReadOSType())
		return
	}

	if *enrollMode {
		if *serverURL == "" || *token == "" {
			log.Fatal("[fatal] --enroll requires --server and --token")
		}
		if err := agent.Enroll(*configPath, *serverURL, *token, *name, *groupName); err != nil {
			log.Fatalf("[fatal] enroll failed: %v", err)
		}
		log.Printf("[agent] enrollment succeeded, config saved to %s", *configPath)
		return
	}

	cfg, err := agent.LoadConfig(*configPath)
	if err != nil {
		log.Fatalf("[fatal] load config failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Println("[agent] shutting down...")
		cancel()
	}()

	client := agent.NewClient(cfg)
	client.Run(ctx)
}
