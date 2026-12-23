#!/bin/bash
# Script to integrate infraproxy into gateway main.go
# 在gateway的main.go中集成基础设施代理功能

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
# 专用 Go 构建缓存隔离（仓内统一口径，见 scripts/lib/gocache.sh）
. "$PROJECT_ROOT/scripts/lib/gocache.sh"
gocache_use integrate-infraproxy

GATEWAY_MAIN="cmd/gateway/main.go"

echo "=== Integrating infraproxy into gateway main.go ==="

# 1. 添加import
echo "Step 1: Adding infraproxy import..."
if ! grep -q "github.com/kaixuan/llm-gateway-go/internal/infraproxy" "$GATEWAY_MAIN"; then
    # 在internal/auth后添加infraproxy导入
    sed -i.bak '/github.com\/kaixuan\/llm-gateway-go\/internal\/auth/a\
	"github.com/kaixuan/llm-gateway-go/internal/infraproxy"
' "$GATEWAY_MAIN"
    echo "✓ Import added"
else
    echo "✓ Import already exists"
fi

# 2. 在Redis初始化后添加infraproxy配置加载和初始化
echo "Step 2: Adding infraproxy initialization..."
if ! grep -q "infraproxy.LoadConfig" "$GATEWAY_MAIN"; then
    # 在sweepDistLockMgr初始化后添加
    sed -i '/defer sweepDistLockMgr.Close()/a\
\
	// ── Infrastructure Proxy (基础设施查询代理) ──\
	// 功能: 将gateway API Key转换为memora JWT, 代理基础设施查询请求\
	// 配置: INFRASTRUCTURE_PROXY_ENABLED=true 启用\
	var infraHandler *infraproxy.Handler\
	infraConfig, err := infraproxy.LoadConfig()\
	if err != nil {\
		slog.Error("load infrastructure proxy config failed", "err", err)\
	} else if infraConfig.Enabled {\
		slog.Info("infrastructure proxy enabled", "memora_url", infraConfig.MemoraURL)\
		infraHandler, err = infraproxy.Setup(infraConfig, fpSlotRedis)\
		if err != nil {\
			slog.Error("setup infrastructure proxy failed", "err", err)\
		} else {\
			slog.Info("infrastructure proxy initialized")\
		}\
	}
' "$GATEWAY_MAIN"
    echo "✓ Initialization code added"
else
    echo "✓ Initialization already exists"
fi

# 3. 在路由注册区域添加infraproxy路由
echo "Step 3: Adding infraproxy routes..."
if ! grep -q "/api/v1/infrastructure" "$GATEWAY_MAIN"; then
    # 在capabilities handler后添加
    sed -i '/NewCapabilitiesHandler(Version(), cfg.Listen)/a\
\
	// Infrastructure query proxy routes (基础设施查询路由)\
	// 功能: 语义搜索、服务器查询、服务查询、数据库查询\
	if infraHandler != nil {\
		mux.HandleFunc("/api/v1/infrastructure/query", infraHandler.ProxyQuery)\
		mux.HandleFunc("/api/v1/infrastructure/server", infraHandler.ProxyServer)\
		mux.HandleFunc("/api/v1/infrastructure/service", infraHandler.ProxyService)\
		mux.HandleFunc("/api/v1/infrastructure/database", infraHandler.ProxyDatabase)\
		mux.HandleFunc("/api/v1/infrastructure/health", infraHandler.HealthCheck)\
		slog.Info("infrastructure proxy routes registered")\
	}
' "$GATEWAY_MAIN"
    echo "✓ Routes added"
else
    echo "✓ Routes already exist"
fi

echo ""
echo "=== Integration Complete ==="
echo ""
echo "Next steps:"
echo "1. Set environment variables:"
echo "   export INFRASTRUCTURE_PROXY_ENABLED=true"
echo "   export MEMORA_URL=http://localhost:12113"
echo "   export IDENTITY_SHARED_SECRET=<secret>"
echo ""
echo "2. Build and test:"
echo "   go build ./cmd/gateway"
echo "   ./gateway"
echo ""
echo "3. Test the endpoints:"
echo "   curl http://localhost:8781/api/v1/infrastructure/health"
echo "   curl -X POST http://localhost:8781/api/v1/infrastructure/query \\"
echo "     -H 'Authorization: Bearer sk-your-key' \\"
echo "     -d '{\"query\":\"211服务器\"}'"
