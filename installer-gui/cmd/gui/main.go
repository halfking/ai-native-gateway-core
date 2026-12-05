package main

import (
	"context"
	"embed"
	"fmt"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	
	"github.com/kxpms/llm-gateway-go/installer-gui/internal/core"
	"github.com/kxpms/llm-gateway-go/installer-gui/internal/database"
	"github.com/kxpms/llm-gateway-go/installer-gui/internal/service"
)

//go:embed all:frontend
var assets embed.FS

// App 应用结构
type App struct {
	ctx context.Context
}

// NewApp 创建应用实例
func NewApp() *App {
	return &App{}
}

// startup 在应用启动时调用
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

// InstallConfig 安装配置
type InstallConfig struct {
	Mode        string `json:"mode"`
	InstallPath string `json:"installPath"`
	Port        string `json:"port"`
	AdminUser   string `json:"adminUser"`
	AdminPass   string `json:"adminPass"`
	DataDir     string `json:"dataDir"`
}

// InstallProgress 安装进度
type InstallProgress struct {
	Step    int    `json:"step"`
	Total   int    `json:"total"`
	Message string `json:"message"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

// Install 执行安装
func (a *App) Install(config InstallConfig) (*InstallProgress, error) {
	// 创建安装配置
	cfg := &core.InstallConfig{
		Mode:        config.Mode,
		InstallPath: config.InstallPath,
		Port:        config.Port,
		AdminUser:   config.AdminUser,
		AdminPass:   config.AdminPass,
		DataDir:     config.DataDir,
	}

	installer := core.NewInstaller(cfg)

	// 步骤 1: 创建目录
	if err := installer.CreateDirectories(); err != nil {
		return &InstallProgress{
			Step:    1,
			Total:   8,
			Message: "创建目录失败",
			Success: false,
			Error:   err.Error(),
		}, err
	}

	// 步骤 2: 生成配置
	if err := installer.GenerateConfig(); err != nil {
		return &InstallProgress{
			Step:    3,
			Total:   8,
			Message: "生成配置失败",
			Success: false,
			Error:   err.Error(),
		}, err
	}

	// 步骤 3: 初始化数据库
	dbCfg := &database.Config{
		DBPath:     fmt.Sprintf("%s\\db\\llm-gateway.db", config.DataDir),
		AdminUser:  config.AdminUser,
		AdminPass:  config.AdminPass,
		AdminEmail: "",
	}

	if err := database.Initialize(dbCfg); err != nil {
		return &InstallProgress{
			Step:    4,
			Total:   8,
			Message: "数据库初始化失败",
			Success: false,
			Error:   err.Error(),
		}, err
	}

	// 步骤 4: 安装服务（可选，需要管理员权限）
	_ = service.InstallService // 仅引用，实际安装需要权限

	return &InstallProgress{
		Step:    8,
		Total:   8,
		Message: "安装完成",
		Success: true,
		Error:   "",
	}, nil
}

// ValidateConfig 验证配置
func (a *App) ValidateConfig(config InstallConfig) map[string]string {
	errors := make(map[string]string)

	if config.InstallPath == "" {
		errors["installPath"] = "安装路径不能为空"
	}

	if config.Port == "" {
		errors["port"] = "端口不能为空"
	}

	if config.AdminUser == "" {
		errors["adminUser"] = "管理员用户名不能为空"
	}

	if config.AdminPass == "" {
		errors["adminPass"] = "管理员密码不能为空"
	} else if len(config.AdminPass) < 8 {
		errors["adminPass"] = "密码长度至少 8 位"
	}

	return errors
}

func main() {
	// 创建应用实例
	app := NewApp()

	// 创建应用配置
	err := wails.Run(&options.App{
		Title:  "LLM Gateway 安装向导",
		Width:  800,
		Height: 600,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 255, G: 255, B: 255, A: 255},
		OnStartup:        app.startup,
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			DisableWindowIcon:    false,
		},
	})

	if err != nil {
		fmt.Println("启动失败:", err.Error())
	}
}
