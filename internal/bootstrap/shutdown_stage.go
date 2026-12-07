package bootstrap

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

type ShutdownStage struct {
	configResult *ConfigResult
	dbResult     *DatabaseResult
	serverStage  *ServerStage
	done         chan struct{}
}

func NewShutdownStage(configResult *ConfigResult, dbStage *DatabaseStage, serverStage *ServerStage) *ShutdownStage {
	return &ShutdownStage{
		configResult: configResult,
		dbResult:     dbStage.Result(),
		serverStage:  serverStage,
		done:         make(chan struct{}),
	}
}

func (s *ShutdownStage) Name() string { return "Shutdown" }

func (s *ShutdownStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.6 - 从 main() 提取优雅关闭逻辑
	// 设置信号监听和优雅关闭流程
	go s.waitForShutdownSignal()
	return nil
}

func (s *ShutdownStage) Cleanup(ctx context.Context) error {
	close(s.done)
	return nil
}

// waitForShutdownSignal blocks until SIGINT or SIGTERM is received.
func (s *ShutdownStage) waitForShutdownSignal() {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	s.done <- struct{}{}
}

// Wait blocks until shutdown signal is received.
func (s *ShutdownStage) Wait() {
	<-s.done
}
