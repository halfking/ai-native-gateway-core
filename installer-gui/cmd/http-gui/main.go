package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// ★ 监听地址与超时 ★
//
//	· 只绑 **127.0.0.1**：这是**安装向导**，不是对外服务
//	  ⇒ 绑 0.0.0.0 会让整个局域网都能触发安装流程。
//	· ReadHeaderTimeout：**必须设**（Go 官方明确点名，gosec G114）。
//	  不设 ⇒ 客户端可以发一个只含部分头的慢速连接，把服务端连接与 goroutine 长期挂住。
//	· WriteTimeout / IdleTimeout：同理，避免慢速响应体长期占用连接。
const (
	listenAddr        = "127.0.0.1:58888"
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
)

// ★ 请求体上限 ★
// ★ 不设上限 ⇒ 单个请求就能把进程内存吃光（decoder 会一直往内存里读）★
const maxRequestBody = 1 << 20 // 1 MiB

// InstallConfig 安装配置
type InstallConfig struct {
	Mode        string `json:"mode"`
	InstallPath string `json:"installPath"`
	Port        string `json:"port"`
	AdminUser   string `json:"adminUser"`
	AdminPass   string `json:"adminPass"`
	DataDir     string `json:"dataDir"`
	AutoStart   bool   `json:"autoStart"`
}

// InstallResponse 安装响应
type InstallResponse struct {
	Success bool   `json:"success"`
	Step    int    `json:"step"`
	Total   int    `json:"total"`
	Message string `json:"message"`
	Error   string `json:"error"`
}

func main() {
	// 获取可执行文件所在目录
	exePath, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	exeDir := filepath.Dir(exePath)

	// 前端文件目录
	frontendDir := filepath.Join(exeDir, "..", "frontend")

	// 创建 HTTP 服务器
	mux := http.NewServeMux()

	// 静态文件服务
	fs := http.FileServer(http.Dir(frontendDir))
	mux.Handle("/", fs)

	// API 端点
	mux.HandleFunc("/api/install", handleInstall)
	mux.HandleFunc("/api/validate", handleValidate)

	// ★ 启动服务器 ★
	// ★ 显式构造 http.Server 以便设置各类超时；★ 直接用 http.ListenAndServe
	// ★ 会让 ReadHeaderTimeout 等全部为 0（= 不设）⇒ 挂起攻击面敞开。
	url := fmt.Sprintf("http://localhost:%s/index-http.html", "58888")

	fmt.Println("======================================")
	fmt.Println("  LLM Gateway 安装向导")
	fmt.Println("======================================")
	fmt.Println()
	fmt.Println("正在启动安装程序...")
	fmt.Println("浏览器将自动打开安装界面")
	fmt.Println()
	fmt.Printf("如果浏览器未自动打开，请访问: %s\n", url)
	fmt.Println()

	// 自动打开浏览器
	go openBrowser(url)

	fmt.Printf("服务器运行在: http://%s\n", listenAddr)
	fmt.Println("请勿关闭此窗口，安装完成后可以关闭")
	fmt.Println()

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

// handleInstall 处理安装请求
//
// ★★ 这个端点当前**没有**接到真正的安装逻辑 ★★
//
//	原实现读取配置后**直接返回 Success: true / "安装完成"**⇒
//	⇒ UI 会显示「安装完成」，★ 而磁盘上什么都没装 ★
//	⇒ 这是**假成功**：★ 比直接报错更坏，★ 因为它会让用户以为装好了 ★
//	⇒ 现在改为**明确返回「未接线」**（501）：★ 诚实失败 ★
//	⇒ 真正接线的待办见 docs/audit-archives/2026-12/12小时内修订审计-2026-12-06-0745.md §4（★ P0-8 ★）。
func handleInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// ★ 限制请求体大小 ★
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)

	var config InstallConfig
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		respondJSON(w, http.StatusBadRequest, InstallResponse{
			Success: false,
			Error:   "配置解析失败: " + err.Error(),
		})
		return
	}

	// ★ 先做配置校验：★ 连非法配置都不该走到「安装」这一步 ★
	if problems := validateConfig(&config); len(problems) > 0 {
		respondJSON(w, http.StatusBadRequest, map[string]string(problems))
		return
	}

	// ★ 不再假装安装成功 ★
	respondJSON(w, http.StatusNotImplemented, InstallResponse{
		Success: false,
		Step:    0,
		Total:   8,
		Message: "安装流程尚未接线到本端点",
		Error:   "install endpoint is not wired to a real installer yet: it never touches the disk (fixed from a fake success that reported '安装完成')",
	})
}

// handleValidate 处理配置验证
func handleValidate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// ★ 限制请求体大小 ★
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)

	var config InstallConfig
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"error": "配置解析失败",
		})
		return
	}

	// 验证配置
	errors := validateConfig(&config)
	respondJSON(w, http.StatusOK, errors)
}

// validateConfig 验证配置
func validateConfig(config *InstallConfig) map[string]string {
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

// respondJSON 返回 JSON 响应
func respondJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// ★ 编码失败要能看出来：★ 客户端提前断开时静默会让人以为写成功了 ★
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("写 JSON 响应失败: %v", err)
	}
}

// openBrowser 打开浏览器
func openBrowser(url string) {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default: // linux
		cmd = exec.Command("xdg-open", url)
	}

	if err := cmd.Start(); err != nil {
		log.Printf("无法打开浏览器: %v\n", err)
		return
	}
	// ★ 必须回收子进程 ★
	// ★ 只 Start 不 Wait ⇒ 子进程退出后留下**僵尸进程**（unix 上不回收 ⇒ 资源泄漏）
	// ★ 而且拿不到退出码 ⇒ xdg-open 不存在/失败时完全无感知。
	go func() {
		if err := cmd.Wait(); err != nil {
			log.Printf("打开浏览器的进程退出异常: %v\n", err)
		}
	}()
}
