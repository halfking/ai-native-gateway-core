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
)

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
	
	// 启动服务器
	port := "58888"
	url := fmt.Sprintf("http://localhost:%s/index-http.html", port)
	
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
	
	// 启动 HTTP 服务器
	fmt.Printf("服务器运行在: http://localhost:%s\n", port)
	fmt.Println("请勿关闭此窗口，安装完成后可以关闭")
	fmt.Println()
	
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		log.Fatal(err)
	}
}

// handleInstall 处理安装请求
func handleInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	
	var config InstallConfig
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		respondJSON(w, InstallResponse{
			Success: false,
			Error:   "配置解析失败: " + err.Error(),
		})
		return
	}
	
	// 模拟安装（实际项目中调用真实的安装逻辑）
	response := InstallResponse{
		Success: true,
		Step:    8,
		Total:   8,
		Message: "安装完成",
	}
	
	respondJSON(w, response)
}

// handleValidate 处理配置验证
func handleValidate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	
	var config InstallConfig
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		respondJSON(w, map[string]string{
			"error": "配置解析失败",
		})
		return
	}
	
	// 验证配置
	errors := validateConfig(&config)
	respondJSON(w, errors)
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
func respondJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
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
	}
}
