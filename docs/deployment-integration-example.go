//go:build ignore
// +build ignore

package main

// ============================================================================
// Session Title Generator 集成示例
// ============================================================================
//
// 本文件展示如何在 cmd/gateway/main.go 中集成 Session Title Generator。
//
// 使用方法：
//   1. 将相关代码片段复制到你的 main.go
//   2. 根据实际项目结构调整导入路径
//   3. 配置环境变量
//   4. 编译并测试
//
// 创建日期：2026-12-03
// 相关迁移：1013_session_title_fields.sql
// ============================================================================

import (
	"log"
	"os"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/domains/promptinjection"
	"github.com/kaixuan/llm-gateway-go/domains/session"
)

// ============================================================================
// 方式 1: 简单集成（推荐用于快速部署）
// ============================================================================

func exampleSimpleIntegration(adminHandler *admin.Handler) {
	// 读取环境变量
	apiKey := os.Getenv("ANTHROPIC_API_KEY")
	
	if apiKey == "" {
		log.Println("⚠ ANTHROPIC_API_KEY not set, title generation will use fallback mode")
		return
	}

	// 创建 LLM 客户端
	llmClient := promptinjection.NewGatewayLLMClient(
		"claude-haiku-3-5",                // model
		"https://api.anthropic.com",       // endpoint
		apiKey,                             // API key
		"",                                 // baseURL（空则使用 endpoint）
	)

	// 创建 TitleGenerator（使用默认配置）
	titleGenerator := session.NewTitleGenerator(
		llmClient,
		"claude-haiku-3-5",  // model
		"concise",           // variant（concise/descriptive/technical）
	)

	// 注入到 admin handler
	adminHandler.SetTitleGenerator(titleGenerator)
	
	log.Println("✓ Session title generator enabled (simple mode)")
}

// ============================================================================
// 方式 2: 完整集成（推荐用于生产环境）
// ============================================================================

func exampleFullIntegration(adminHandler *admin.Handler) {
	// 初始化 TitleGenerator（带完整配置和错误处理）
	titleGen := initTitleGenerator()
	
	if titleGen != nil {
		adminHandler.SetTitleGenerator(titleGen)
		log.Println("✓ Session title generator enabled")
	} else {
		log.Println("⚠ Session title generator disabled (fallback mode)")
	}
}

// initTitleGenerator 初始化标题生成器（带完整配置）
func initTitleGenerator() *session.TitleGenerator {
	// 1. 检查功能开关
	if os.Getenv("TITLE_GENERATION_ENABLED") == "false" {
		log.Println("Title generation explicitly disabled")
		return nil
	}

	// 2. 读取配置
	config := struct {
		Model    string
		Endpoint string
		APIKey   string
		Variant  string
	}{
		Model:    getEnvWithDefault("TITLE_LLM_MODEL", "claude-haiku-3-5"),
		Endpoint: getEnvWithDefault("TITLE_LLM_ENDPOINT", "https://api.anthropic.com"),
		APIKey:   getTitleAPIKey(), // 优先级：TITLE_LLM_API_KEY > ANTHROPIC_API_KEY > LLM_API_KEY
		Variant:  getEnvWithDefault("TITLE_VARIANT", "concise"),
	}

	// 3. 验证配置
	if config.APIKey == "" {
		log.Println("WARNING: No API key found for title generation")
		log.Println("  Set one of: TITLE_LLM_API_KEY, ANTHROPIC_API_KEY, LLM_API_KEY")
		return nil
	}

	// 验证 variant
	validVariants := map[string]bool{
		"concise":     true,
		"descriptive": true,
		"technical":   true,
	}
	if !validVariants[config.Variant] {
		log.Printf("WARNING: Invalid variant '%s', using 'concise'", config.Variant)
		config.Variant = "concise"
	}

	// 4. 创建 LLM 客户端
	llmClient := promptinjection.NewGatewayLLMClient(
		config.Model,
		config.Endpoint,
		config.APIKey,
		"", // baseURL
	)

	// 5. 创建 TitleGenerator
	titleGen := session.NewTitleGenerator(llmClient, config.Model, config.Variant)

	// 6. 记录配置（用于调试）
	log.Printf("Title generator initialized:")
	log.Printf("  Model:    %s", config.Model)
	log.Printf("  Endpoint: %s", config.Endpoint)
	log.Printf("  Variant:  %s", config.Variant)
	log.Printf("  API Key:  %s", maskAPIKey(config.APIKey))

	return titleGen
}

// ============================================================================
// 方式 3: 带监控的集成（推荐用于大规模生产）
// ============================================================================

func exampleIntegrationWithMonitoring(adminHandler *admin.Handler) {
	titleGen := initTitleGenerator()
	
	if titleGen == nil {
		return
	}

	// 注入到 admin handler
	adminHandler.SetTitleGenerator(titleGen)

	// 启动监控 goroutine（定期输出统计信息）
	go monitorTitleGenerator(titleGen)

	log.Println("✓ Session title generator enabled with monitoring")
}

// monitorTitleGenerator 定期输出统计信息
func monitorTitleGenerator(tg *session.TitleGenerator) {
	// 注意：这只是示例，实际应该使用专门的监控系统
	// 如 Prometheus metrics
	
	// 每 5 分钟输出一次统计
	// ticker := time.NewTicker(5 * time.Minute)
	// defer ticker.Stop()
	
	// for range ticker.C {
	// 	stats := tg.GetStats()
	// 	log.Printf("Title Generator Stats: %+v", stats)
	// }
}

// ============================================================================
// 辅助函数
// ============================================================================

// getEnvWithDefault 获取环境变量，如果不存在则返回默认值
func getEnvWithDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getTitleAPIKey 按优先级获取 API key
// 优先级：TITLE_LLM_API_KEY > ANTHROPIC_API_KEY > LLM_API_KEY
func getTitleAPIKey() string {
	// 1. 专用的标题生成 key
	if key := os.Getenv("TITLE_LLM_API_KEY"); key != "" {
		return key
	}

	// 2. Anthropic 主 key
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		return key
	}

	// 3. 通用 LLM key
	if key := os.Getenv("LLM_API_KEY"); key != "" {
		return key
	}

	return ""
}

// maskAPIKey 遮盖 API key（用于日志输出）
func maskAPIKey(key string) string {
	if len(key) <= 8 {
		return "***"
	}
	return key[:4] + "***" + key[len(key)-4:]
}

// ============================================================================
// 在 main() 函数中的实际使用
// ============================================================================

func exampleMainFunction() {
	// ... 前面的初始化代码 ...

	// 初始化数据库
	// db := initDatabase()

	// 初始化 admin handler
	// adminHandler := admin.NewHandler(db)

	// ... 其他依赖注入 ...

	// ========================================================================
	// 集成 Session Title Generator
	// ========================================================================
	//
	// 选择一种方式：
	//
	// 方式 1: 简单集成（快速部署）
	// exampleSimpleIntegration(adminHandler)
	//
	// 方式 2: 完整集成（推荐）
	// exampleFullIntegration(adminHandler)
	//
	// 方式 3: 带监控的集成（大规模生产）
	// exampleIntegrationWithMonitoring(adminHandler)
	//
	// ========================================================================

	// ... 后续代码（启动 HTTP 服务器等）...
}

// ============================================================================
// 配置验证函数（可选，用于启动时检查）
// ============================================================================

// validateTitleGeneratorConfig 验证配置是否正确
func validateTitleGeneratorConfig() error {
	// 检查功能是否启用
	if os.Getenv("TITLE_GENERATION_ENABLED") == "false" {
		log.Println("Title generation disabled by config")
		return nil
	}

	// 检查 API key
	if getTitleAPIKey() == "" {
		log.Println("WARNING: Title generation enabled but no API key found")
		log.Println("  Title generation will use fallback mode (simple truncation)")
		// 注意：这不是错误，只是警告
		return nil
	}

	// 检查 variant
	variant := getEnvWithDefault("TITLE_VARIANT", "concise")
	validVariants := []string{"concise", "descriptive", "technical"}
	valid := false
	for _, v := range validVariants {
		if variant == v {
			valid = true
			break
		}
	}
	if !valid {
		log.Printf("WARNING: Invalid TITLE_VARIANT='%s', will use 'concise'", variant)
	}

	log.Println("✓ Title generator configuration validated")
	return nil
}

// ============================================================================
// 使用说明
// ============================================================================
//
// 1. 在你的 main.go 中导入必需的包：
//    import (
//        "github.com/kaixuan/llm-gateway-go/admin"
//        "github.com/kaixuan/llm-gateway-go/domains/promptinjection"
//        "github.com/kaixuan/llm-gateway-go/domains/session"
//    )
//
// 2. 在 main() 函数中，找到 admin handler 初始化的位置
//
// 3. 在 admin handler 初始化之后，添加以下代码：
//    
//    // Session Title Generator
//    if titleGen := initTitleGenerator(); titleGen != nil {
//        adminHandler.SetTitleGenerator(titleGen)
//        log.Println("✓ Session title generator enabled")
//    }
//
// 4. 复制 initTitleGenerator() 和相关辅助函数到你的 main.go
//
// 5. 配置环境变量（至少需要设置 ANTHROPIC_API_KEY）
//
// 6. 编译并测试：
//    go build ./cmd/gateway
//    ./gateway
//
// 7. 验证集成：
//    - 检查启动日志是否包含 "✓ Session title generator enabled"
//    - 调用 API 端点测试功能
//
// ============================================================================
