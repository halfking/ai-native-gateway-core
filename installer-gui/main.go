package main

import (
	"context"
	"embed"
	"fmt"
	"runtime"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/kxpms/llm-gateway-go/installer-gui/internal/core"
	"github.com/kxpms/llm-gateway-go/installer-gui/internal/database"
	"github.com/kxpms/llm-gateway-go/installer-gui/internal/service"
)

//go:embed all:frontend/dist
var assets embed.FS

// App 应用结构
type App struct {
	ctx     context.Context
	isAdmin bool
}

// NewApp 创建应用实例
func NewApp() *App {
	isAdmin, _ := core.IsAdmin()
	return &App{
		isAdmin: isAdmin,
	}
}

// startup 在应用启动时调用
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

// CheckAdminPrivilege 检查管理员权限
func (a *App) CheckAdminPrivilege() map[string]interface{} {
	return map[string]interface{}{
		"isAdmin": a.isAdmin,
		"message": core.RequireAdminMessage(),
		"os":      runtime.GOOS,
	}
}

// InstallConfig 安装配置
type InstallConfig struct {
	Mode        string `json:"mode"`        // "full" or "portable"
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
	// 验证安装模式与权限匹配
	if config.Mode == "full" && !a.isAdmin {
		return &InstallProgress{
			Step:    0,
			Total:   8,
			Message: "完整模式需要管理员权限",
			Success: false,
			Error:   "Full installation mode requires administrator privileges. Please run as administrator or choose portable mode.",
		}, fmt.Errorf("admin privileges required for full mode")
	}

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

	// 步骤 4: 安装服务（仅在完整模式且有管理员权限时）
	if config.Mode == "full" && a.isAdmin {
		if err := service.InstallService(config.InstallPath, config.Port); err != nil {
			return &InstallProgress{
				Step:    6,
				Total:   8,
				Message: "安装服务失败",
				Success: false,
				Error:   err.Error(),
			}, err
		}
	}

	var message string
	if config.Mode == "portable" {
		message = "安装完成（便携模式，未安装系统服务）"
	} else {
		message = "安装完成（已安装为系统服务）"
	}

	return &InstallProgress{
		Step:    8,
		Total:   8,
		Message: message,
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

	// 验证模式
	if config.Mode != "full" && config.Mode != "portable" {
		errors["mode"] = "无效的安装模式"
	}

	// 如果选择完整模式但没有管理员权限，给出提示
	if config.Mode == "full" && !a.isAdmin {
		errors["mode"] = "完整模式需要管理员权限，请以管理员身份运行或选择便携模式"
	}

	return errors
}

func main() {
	// 创建应用实例
	app := NewApp()

	// 在 Windows 上，如果不是管理员，显示警告对话框
	if runtime.GOOS == "windows" && !app.isAdmin {
		fmt.Println("⚠️  警告: 未以管理员身份运行")
		fmt.Println(core.RequireAdminMessage())
		fmt.Println("\n您仍然可以继续，但只能使用便携模式（无系统服务）。")
		fmt.Println("建议以管理员身份运行以使用完整功能。\n")
	}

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
