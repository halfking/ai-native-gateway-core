package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/kxpms/llm-gateway-go/installer-gui/internal/core"
	"github.com/kxpms/llm-gateway-go/installer-gui/internal/database"
	"github.com/kxpms/llm-gateway-go/installer-gui/internal/service"
)

// 安装步骤
type step int

const (
	stepPrivilegeCheck step = iota
	stepWelcome
	stepMode
	stepConfig
	stepConfirm
	stepInstalling
	stepComplete
)

// 安装模式
type installMode int

const (
	modePortable installMode = iota
	modeFull
)

// 配置
type config struct {
	Mode        installMode
	InstallPath string
	Port        string
	AdminUser   string
	AdminPass   string
	DataDir     string
}

// 模型
type model struct {
	step         step
	config       config
	cursor       int
	textInputs   []textinput.Model
	progress     progress.Model
	installStep  int
	installSteps []string
	err          error
	quitting     bool
	installError string
	isAdmin      bool
}

// 样式
var (
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#00D9FF")).
			MarginTop(1).
			MarginBottom(1)

	boxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#874BFD")).
			Padding(1, 2)

	selectedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#00D9FF")).
			Bold(true)

	unselectedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666"))

	helpStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")).
			MarginTop(1)

	successStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#00FF00")).
			Bold(true)

	errorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF0000")).
			Bold(true)

	warningStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFA500")).
			Bold(true)
)

// 初始化
func initialModel() model {
	// Check admin privileges
	isAdmin, _ := core.IsAdmin()

	// 创建文本输入
	inputs := make([]textinput.Model, 5)

	inputs[0] = textinput.New()
	inputs[0].Placeholder = "C:\\Program Files\\LLM Gateway"
	inputs[0].SetValue("C:\\Program Files\\LLM Gateway")
	inputs[0].CharLimit = 256
	inputs[0].Width = 50

	inputs[1] = textinput.New()
	inputs[1].Placeholder = "8781"
	inputs[1].SetValue("8781")
	inputs[1].CharLimit = 5
	inputs[1].Width = 10

	inputs[2] = textinput.New()
	inputs[2].Placeholder = "admin"
	inputs[2].SetValue("admin")
	inputs[2].CharLimit = 32
	inputs[2].Width = 30

	inputs[3] = textinput.New()
	inputs[3].Placeholder = "••••••••"
	inputs[3].EchoMode = textinput.EchoPassword
	inputs[3].EchoCharacter = '•'
	inputs[3].CharLimit = 64
	inputs[3].Width = 30

	inputs[4] = textinput.New()
	inputs[4].Placeholder = "C:\\ProgramData\\LLM Gateway\\data"
	inputs[4].SetValue("C:\\ProgramData\\LLM Gateway\\data")
	inputs[4].CharLimit = 256
	inputs[4].Width = 50

	prog := progress.New(progress.WithDefaultGradient())

	steps := []string{
		"创建目录结构",
		"复制二进制文件",
		"生成配置文件",
		"初始化 SQLite 数据库",
		"应用数据库迁移",
		"创建管理员账号",
		"安装系统服务",
		"启动服务",
	}

	return model{
		step:         stepPrivilegeCheck,
		config:       config{Mode: modePortable},
		textInputs:   inputs,
		progress:     prog,
		installSteps: steps,
		isAdmin:      isAdmin,
	}
}

func (m model) Init() tea.Cmd {
	return textinput.Blink
}

// 更新
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			m.quitting = true
			return m, tea.Quit

		case "enter":
			return m.handleEnter()

		case "up", "k":
			if m.step == stepMode && m.cursor > 0 {
				m.cursor--
			} else if m.step == stepConfig && m.cursor > 0 {
				m.cursor--
				m.textInputs[m.cursor].Focus()
				m.textInputs[m.cursor+1].Blur()
			}

		case "down", "j":
			if m.step == stepMode && m.cursor < 1 {
				m.cursor++
			} else if m.step == stepConfig && m.cursor < len(m.textInputs)-1 {
				m.textInputs[m.cursor].Blur()
				m.cursor++
				m.textInputs[m.cursor].Focus()
			}

		case "tab":
			if m.step == stepConfig {
				m.textInputs[m.cursor].Blur()
				m.cursor = (m.cursor + 1) % len(m.textInputs)
				m.textInputs[m.cursor].Focus()
			}
		}

	case progress.FrameMsg:
		progressModel, cmd := m.progress.Update(msg)
		m.progress = progressModel.(progress.Model)
		return m, cmd

	case installTickMsg:
		if m.step == stepInstalling && m.installStep < len(m.installSteps) {
			// 执行实际的安装步骤
			if err := m.executeInstallStep(); err != nil {
				m.installError = err.Error()
				m.step = stepComplete
				return m, nil
			}

			m.installStep++
			if m.installStep < len(m.installSteps) {
				return m, tickCmd()
			} else {
				m.step = stepComplete
			}
		}
	}

	if m.step == stepConfig {
		cmd := m.updateInputs(msg)
		return m, cmd
	}

	return m, nil
}

// handleEnter 处理回车键
func (m model) handleEnter() (tea.Model, tea.Cmd) {
	switch m.step {
	case stepPrivilegeCheck:
		m.step = stepWelcome
	case stepWelcome:
		m.step = stepMode
	case stepMode:
		if m.cursor == 0 {
			m.config.Mode = modePortable
		} else {
			m.config.Mode = modeFull
		}
		
		// 如果选择完整模式但没有管理员权限，显示错误
		if m.config.Mode == modeFull && !m.isAdmin {
			m.installError = "完整模式需要管理员权限。请以管理员身份运行或选择便携模式。"
			m.step = stepComplete
			return m, nil
		}
		
		m.step = stepConfig
		m.textInputs[0].Focus()
	case stepConfig:
		m.config.InstallPath = m.textInputs[0].Value()
		m.config.Port = m.textInputs[1].Value()
		m.config.AdminUser = m.textInputs[2].Value()
		m.config.AdminPass = m.textInputs[3].Value()
		m.config.DataDir = m.textInputs[4].Value()
		m.step = stepConfirm
	case stepConfirm:
		m.step = stepInstalling
		return m, tickCmd()
	case stepComplete:
		m.quitting = true
		return m, tea.Quit
	}
	return m, nil
}

// updateInputs 更新输入框
func (m *model) updateInputs(msg tea.Msg) tea.Cmd {
	cmds := make([]tea.Cmd, len(m.textInputs))

	for i := range m.textInputs {
		m.textInputs[i], cmds[i] = m.textInputs[i].Update(msg)
	}

	return tea.Batch(cmds...)
}

// executeInstallStep 执行实际的安装步骤
func (m *model) executeInstallStep() error {
	modeStr := "portable"
	if m.config.Mode == modeFull {
		modeStr = "full"
	}

	cfg := &core.InstallConfig{
		Mode:        modeStr,
		InstallPath: m.config.InstallPath,
		Port:        m.config.Port,
		AdminUser:   m.config.AdminUser,
		AdminPass:   m.config.AdminPass,
		DataDir:     m.config.DataDir,
	}

	installer := core.NewInstaller(cfg)

	switch m.installStep {
	case 0: // 创建目录结构
		return installer.CreateDirectories()
	case 1: // 复制二进制文件
		exePath, err := os.Executable()
		if err != nil {
			return err
		}
		return installer.CopyBinary(exePath)
	case 2: // 生成配置文件
		return installer.GenerateConfig()
	case 3: // 初始化 SQLite 数据库
		dbCfg := &database.Config{
			DBPath:     filepath.Join(m.config.DataDir, "db", "llm-gateway.db"),
			AdminUser:  m.config.AdminUser,
			AdminPass:  m.config.AdminPass,
			AdminEmail: "",
		}
		return database.Initialize(dbCfg)
	case 4, 5: // 数据库迁移和管理员账号（已在初始化中完成）
		return nil
	case 6: // 安装系统服务（仅在完整模式且有管理员权限时）
		if m.config.Mode == modeFull && m.isAdmin {
			return service.InstallService(m.config.InstallPath, m.config.Port)
		}
		return nil
	case 7: // 启动服务
		if m.config.Mode == modeFull && m.isAdmin {
			// Service already started by InstallService
		}
		return nil
	}

	return nil
}

// 视图
func (m model) View() string {
	if m.quitting {
		return "再见！\n"
	}

	switch m.step {
	case stepPrivilegeCheck:
		return m.viewPrivilegeCheck()
	case stepWelcome:
		return m.viewWelcome()
	case stepMode:
		return m.viewMode()
	case stepConfig:
		return m.viewConfig()
	case stepConfirm:
		return m.viewConfirm()
	case stepInstalling:
		return m.viewInstalling()
	case stepComplete:
		return m.viewComplete()
	}

	return ""
}

func (m model) viewPrivilegeCheck() string {
	content := titleStyle.Render("🔒 权限检查") + "\n\n"

	if m.isAdmin {
		content += successStyle.Render("✓ 已检测到管理员权限\n\n")
		content += "您可以选择：\n"
		content += "• 完整模式（包含系统服务）\n"
		content += "• 便携模式（无需服务）\n\n"
	} else {
		content += warningStyle.Render("⚠ 未以管理员身份运行\n\n")
		content += "当前限制：\n"
		content += "• 只能使用便携模式\n"
		content += "• 无法安装为系统服务\n"
		content += "• 功能受限\n\n"

		if runtime.GOOS == "windows" {
			content += "建议操作：\n"
			content += "1. 关闭当前程序\n"
			content += "2. 右键点击安装程序\n"
			content += "3. 选择\"以管理员身份运行\"\n\n"
		}
	}

	content += helpStyle.Render("按 Enter 继续  Ctrl+C 退出")

	return boxStyle.Render(content)
}

func (m model) viewWelcome() string {
	content := titleStyle.Render("🚀 LLM Gateway 安装向导") + "\n\n"
	content += "欢迎使用 LLM Gateway 安装程序\n\n"
	content += "版本：v2.6.20\n"
	content += "构建：2026-12-05\n\n"
	content += "本向导将引导您完成安装过程。\n\n"
	content += helpStyle.Render("按 Enter 继续  Ctrl+C 退出")

	return boxStyle.Render(content)
}

func (m model) viewMode() string {
	content := titleStyle.Render("选择安装模式") + "\n\n"

	modes := []struct {
		name     string
		desc     []string
		disabled bool
	}{
		{
			"便携模式（推荐）",
			[]string{
				"✓ 单机部署，无需 Docker",
				"✓ 内置 SQLite 数据库",
				"✓ 5 分钟快速安装",
				"✓ 无需管理员权限",
				"磁盘需求：~500 MB",
			},
			false,
		},
		{
			"完整模式",
			[]string{
				"✓ 生产级部署",
				"✓ 安装为系统服务",
				"✓ 自动启动",
				"需要：管理员权限",
				"磁盘需求：~1 GB",
			},
			!m.isAdmin,
		},
	}

	for i, mode := range modes {
		style := unselectedStyle
		cursor := "  "
		if i == m.cursor {
			style = selectedStyle
			cursor = "→ "
		}

		if mode.disabled {
			content += "  " + unselectedStyle.Render("✗ "+mode.name+" (需要管理员权限)") + "\n"
			for _, line := range mode.desc {
				content += "    " + unselectedStyle.Render(line) + "\n"
			}
		} else {
			content += cursor + style.Render(mode.name) + "\n"
			for _, line := range mode.desc {
				if i == m.cursor {
					content += "  " + style.Render(line) + "\n"
				} else {
					content += "  " + unselectedStyle.Render(line) + "\n"
				}
			}
		}
		content += "\n"
	}

	content += helpStyle.Render("↑/↓ 选择  Enter 确认  Ctrl+C 退出")

	return boxStyle.Render(content)
}

func (m model) viewConfig() string {
	content := titleStyle.Render("配置设置") + "\n\n"

	labels := []string{
		"安装路径：",
		"服务端口：",
		"管理员用户名：",
		"管理员密码：",
		"数据目录：",
	}

	for i, label := range labels {
		cursor := "  "
		if i == m.cursor {
			cursor = "→ "
		}
		content += cursor + label + "\n"
		content += "  " + m.textInputs[i].View() + "\n\n"
	}

	content += helpStyle.Render("Tab/↑/↓ 切换  Enter 下一步  Ctrl+C 退出")

	return boxStyle.Render(content)
}

func (m model) viewConfirm() string {
	content := titleStyle.Render("安装确认") + "\n\n"

	mode := "便携模式"
	if m.config.Mode == modeFull {
		mode = "完整模式（包含系统服务）"
	}

	content += "请确认以下配置：\n\n"
	content += fmt.Sprintf("安装模式：  %s\n", mode)
	content += fmt.Sprintf("安装路径：  %s\n", m.config.InstallPath)
	content += fmt.Sprintf("服务端口：  %s\n", m.config.Port)
	content += fmt.Sprintf("管理员用户：%s\n", m.config.AdminUser)
	content += fmt.Sprintf("数据目录：  %s\n\n", m.config.DataDir)

	diskSpace := "~500 MB"
	if m.config.Mode == modeFull {
		diskSpace = "~1 GB"
	}
	content += fmt.Sprintf("磁盘空间需求：%s\n\n", diskSpace)

	content += helpStyle.Render("Enter 开始安装  Ctrl+C 取消")

	return boxStyle.Render(content)
}

func (m model) viewInstalling() string {
	content := titleStyle.Render("正在安装 LLM Gateway...") + "\n\n"

	percent := float64(m.installStep) / float64(len(m.installSteps))
	content += m.progress.ViewAs(percent) + "\n\n"

	if m.installStep < len(m.installSteps) {
		content += fmt.Sprintf("当前步骤：%s\n\n", m.installSteps[m.installStep])
	}

	content += "已完成：\n"
	for i, step := range m.installSteps {
		// Skip service-related steps in portable mode
		if m.config.Mode == modePortable && (i == 6 || i == 7) {
			continue
		}

		if i < m.installStep {
			content += successStyle.Render("  ✓ ") + step + "\n"
		} else if i == m.installStep {
			content += "  ⏳ " + step + "\n"
		} else {
			content += "  ⌛ " + step + "\n"
		}
	}

	return boxStyle.Render(content)
}

func (m model) viewComplete() string {
	if m.installError != "" {
		content := titleStyle.Render("❌ 安装失败") + "\n\n"
		content += errorStyle.Render("错误信息：\n")
		content += m.installError + "\n\n"
		content += helpStyle.Render("按 Enter 退出")
		return boxStyle.Render(content)
	}

	content := titleStyle.Render("✅ 安装成功完成！") + "\n\n"

	if m.config.Mode == modePortable {
		content += "LLM Gateway 已成功安装（便携模式）。\n\n"
		content += warningStyle.Render("注意：") + " 便携模式未安装系统服务\n"
		content += "您需要手动启动程序：\n"
		content += fmt.Sprintf("  cd \"%s\"\n", m.config.InstallPath)
		content += "  .\\llm-gateway-go.exe\n\n"
	} else {
		content += "LLM Gateway 已成功安装为系统服务。\n\n"
		content += successStyle.Render("🟢 服务已自动启动\n\n")
	}

	content += "访问地址：\n"
	content += successStyle.Render(fmt.Sprintf("🌐 http://localhost:%s\n\n", m.config.Port))

	content += "管理员账号：\n"
	content += fmt.Sprintf("👤 用户名：%s\n", m.config.AdminUser)
	content += "🔑 密码：（您设置的密码）\n\n"

	content += "安装位置：\n"
	content += fmt.Sprintf("📁 %s\n\n", m.config.InstallPath)

	content += helpStyle.Render("按 Enter 退出")

	return boxStyle.Render(content)
}

type installTickMsg time.Time

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return installTickMsg(t)
	})
}

func main() {
	// Early privilege check for immediate feedback
	isAdmin, err := core.IsAdmin()
	if err != nil {
		fmt.Printf("❌ 权限检查失败: %v\n", err)
		os.Exit(1)
	}

	if !isAdmin && runtime.GOOS == "windows" {
		fmt.Println(warningStyle.Render("⚠️  警告: 未以管理员身份运行"))
		fmt.Println()
		fmt.Println(core.RequireAdminMessage())
		fmt.Println()
		fmt.Println("您仍然可以继续，但只能使用便携模式（无系统服务）。")
		fmt.Println()
	}

	p := tea.NewProgram(initialModel())
	if _, err := p.Run(); err != nil {
		fmt.Printf("错误: %v\n", err)
		os.Exit(1)
	}
}
