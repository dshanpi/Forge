package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/dshanpi/Forge/internal/api"
	"github.com/dshanpi/Forge/internal/artifact"
	"github.com/dshanpi/Forge/internal/events"
	"github.com/dshanpi/Forge/internal/lynx"
	"github.com/dshanpi/Forge/internal/service"
	"github.com/dshanpi/Forge/internal/store"
	"github.com/dshanpi/Forge/internal/worker"
	"github.com/dshanpi/Forge/internal/workspace"
)

func main() {
	dataDir := os.Getenv("LYNX_AI_DATA")
	if dataDir == "" {
		dataDir = "./data"
	}
	db, err := store.Open(filepath.Join(dataDir, "sqlite", "orchestrator.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	hub := events.NewHub(512)
	configuredProviders := []worker.Provider{worker.NewSimulatedProvider("codex-sim"), worker.NewSimulatedProvider("claude-code-sim"), worker.NewSimulatedProvider("harness-sim"), worker.NewSimulatedProvider("openhands-sim"), worker.NewSimulatedProvider("docsagent-sim")}
	if binary := findProviderBinary("codex", "FORGE_CODEX_BIN"); binary != "" {
		configuredProviders = append(configuredProviders, worker.NewCLIProvider("codex", worker.CLICodex, binary))
	}
	if binary := findProviderBinary("claude", "FORGE_CLAUDE_BIN"); binary != "" {
		configuredProviders = append(configuredProviders, worker.NewCLIProvider("claude-code", worker.CLIClaude, binary))
	}
	for _, configured := range []struct {
		name, environment string
		kind              worker.CLIKind
	}{{"harness", "FORGE_HARNESS_ADAPTER_BIN", worker.CLIHarness}, {"openhands", "FORGE_OPENHANDS_ADAPTER_BIN", worker.CLIOpenHands}, {"docsagent", "FORGE_DOCSAGENT_ADAPTER_BIN", worker.CLIDocsAgent}} {
		if binary := os.Getenv(configured.environment); binary != "" {
			if info, err := os.Stat(binary); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				configuredProviders = append(configuredProviders, worker.NewCLIProvider(configured.name, configured.kind, binary))
			}
		}
	}
	providers := worker.NewRegistry(configuredProviders...)
	orchestrator := service.New(db, hub, providers)
	orchestrator.Artifacts = &artifact.Store{Root: filepath.Join(dataDir, "artifacts")}
	orchestrator.Lynx = &lynx.MCPAdapter{DB: db.DB(), PollInterval: time.Second}
	orchestrator.Workspaces = &workspace.Manager{Root: filepath.Join(dataDir, "workspaces"), RepositoriesRoot: filepath.Join(dataDir, "repositories")}
	if err := orchestrator.ReconcileAfterRestart(context.Background()); err != nil {
		log.Fatal(err)
	}
	dispatchContext, stopDispatch := context.WithCancel(context.Background())
	defer stopDispatch()
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			if _, err := orchestrator.DispatchOutbox(dispatchContext, 200); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("outbox dispatch failed: %v", err)
			}
			select {
			case <-dispatchContext.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	server := api.New(orchestrator, os.Getenv("LYNX_AI_TOKEN"))
	address := os.Getenv("LYNX_AI_LISTEN")
	if address == "" {
		address = "127.0.0.1:43127"
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatal(err)
	}
	httpServer := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		log.Printf("Project Supervisor listening on http://%s", listener.Addr())
		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func findProviderBinary(name, environmentKey string) string {
	if configured := os.Getenv(environmentKey); configured != "" {
		if info, err := os.Stat(configured); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return configured
		}
	}
	if binary, err := exec.LookPath(name); err == nil {
		return binary
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	candidates := []string{filepath.Join(userHome, ".local", "bin", name), filepath.Join(userHome, ".npm-global", "bin", name)}
	if matches, _ := filepath.Glob(filepath.Join(userHome, ".nvm", "versions", "node", "*", "bin", name)); len(matches) > 0 {
		sort.Strings(matches)
		for index := len(matches) - 1; index >= 0; index-- {
			candidates = append(candidates, matches[index])
		}
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	return ""
}
