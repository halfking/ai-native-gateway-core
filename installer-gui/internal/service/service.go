package service

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/kardianos/service"
)

// Config 服务配置
type Config struct {
	Name        string
	DisplayName string
	Description string
	Executable  string
	Arguments   []string
	WorkingDir  string
}

// Manager 服务管理器
type Manager struct {
	cfg     *Config
	service service.Service
}

// NewManager 创建服务管理器
func NewManager(cfg *Config) (*Manager, error) {
	svcConfig := &service.Config{
		Name:             cfg.Name,
		DisplayName:      cfg.DisplayName,
		Description:      cfg.Description,
		Executable:       cfg.Executable,
		Arguments:        cfg.Arguments,
		WorkingDirectory: cfg.WorkingDir,
	}

	prg := &program{}
	svc, err := service.New(prg, svcConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create service: %w", err)
	}

	return &Manager{
		cfg:     cfg,
		service: svc,
	}, nil
}

// Install 安装系统服务
func (m *Manager) Install() error {
	status, err := m.service.Status()
	if err == nil {
		return fmt.Errorf("service already exists, status: %v", status)
	}

	err = m.service.Install()
	if err != nil {
		return fmt.Errorf("failed to install service: %w", err)
	}

	fmt.Printf("Service installed: %s\n", m.cfg.DisplayName)
	return nil
}

// Start 启动服务
func (m *Manager) Start() error {
	err := m.service.Start()
	if err != nil {
		return fmt.Errorf("failed to start service: %w", err)
	}

	fmt.Printf("Service started: %s\n", m.cfg.DisplayName)
	return nil
}

// Stop 停止服务
func (m *Manager) Stop() error {
	err := m.service.Stop()
	if err != nil {
		return fmt.Errorf("failed to stop service: %w", err)
	}

	fmt.Printf("Service stopped: %s\n", m.cfg.DisplayName)
	return nil
}

// Uninstall 卸载服务
func (m *Manager) Uninstall() error {
	_ = m.Stop()

	err := m.service.Uninstall()
	if err != nil {
		return fmt.Errorf("failed to uninstall service: %w", err)
	}

	fmt.Printf("Service uninstalled: %s\n", m.cfg.DisplayName)
	return nil
}

// Status 获取服务状态
func (m *Manager) Status() (service.Status, error) {
	status, err := m.service.Status()
	if err != nil {
		return service.StatusUnknown, fmt.Errorf("failed to get service status: %w", err)
	}

	return status, nil
}

// StatusString 获取服务状态字符串
func (m *Manager) StatusString() (string, error) {
	status, err := m.Status()
	if err != nil {
		return "unknown", err
	}

	switch status {
	case service.StatusRunning:
		return "running", nil
	case service.StatusStopped:
		return "stopped", nil
	default:
		return "unknown", nil
	}
}

// program implements service.Interface
type program struct{}

func (p *program) Start(s service.Service) error {
	return nil
}

func (p *program) Stop(s service.Service) error {
	return nil
}

// InstallService 安装 LLM Gateway 服务的便捷函数
func InstallService(installPath string, port string) error {
	execPath := filepath.Join(installPath, "llm-gateway-go")
	if runtime.GOOS == "windows" {
		execPath += ".exe"
	}

	if _, err := os.Stat(execPath); os.IsNotExist(err) {
		return fmt.Errorf("executable not found: %s", execPath)
	}

	cfg := &Config{
		Name:        "llm-gateway",
		DisplayName: "LLM Gateway",
		Description: "AI Model Gateway Service",
		Executable:  execPath,
		Arguments:   []string{"--port", port},
		WorkingDir:  installPath,
	}

	mgr, err := NewManager(cfg)
	if err != nil {
		return err
	}

	if err := mgr.Install(); err != nil {
		return err
	}

	if err := mgr.Start(); err != nil {
		return fmt.Errorf("installed but failed to start: %w", err)
	}

	return nil
}
