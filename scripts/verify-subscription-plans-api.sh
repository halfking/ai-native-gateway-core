#!/bin/bash
# LLM Gateway 套餐系统验证脚本
# 用途: 验证subscription_plans API端点是否正常工作
# 执行环境: 245或154
# 前提: 必须先执行migrate-subscription-plans-prod.sh

set -e

# ★ L417 轮：★ 本脚本此前是**哑弹**（★ 交付文档却写「✅ 可用」 ★）⇒ ★ 修四处硬伤 ＋ 一处半哑弹 ★
#   ① `--connect-timeout5`（★ 缺空格 ⇒ curl 认不得该选项、★ 退出码 2 ⇒ 脚本在第 0 步就判「服务未运行」 ★）
#   ② `-w "%{http_code}""$API_URL"`（★ 缺空格 ⇒ URL 被并进 -w 格式串 ⇒ curl **收不到 URL**、★ 退出码 2
#      ⇒ ★ `set -e` 下 `HTTP_CODE=$(...)` 这一条赋值语句**当场中止脚本**（★ 实测退出码 2 ★）★）
#   ③ `Authorization: Bearer$ADMIN_TOKEN`（★ 缺空格 ⇒ 头值变成 `Bearer<token>` ⇒ **鉴权必然失败** ★）
#   ④ `("..." "base_price_cents""is_active")`（★ bash 相邻字面量**拼接** ⇒ 数组里只剩一个
#      `base_price_centsis_active` ⇒ ★ `base_price_cents`／`is_active` **两个字段从没被验过** ★）
#   ⑤ 失败分支只 `echo ❌`、★ 不改退出码 ⇒ ★ 脚本会**带着 ❌ 退出 0** ⇒ ★ 半哑弹 ⇒ 本轮改成失败计数 ＋ 末尾 `exit 1`
#   ⑥ `[ "$HTTP_CODE" = "401"]`（★ `]` 前缺空格 ⇒ ★ `bash -n` **查不出来**（★ 语法合法、★ 只是实参个数不对 ★）
#      ⇒ ★ **运行期**报 `[: missing ']'` ⇒ ★ 401 分支永远走不通 ⇒ ★ 只在 403 时才被短路掩盖 ★）★
FAIL_COUNT=0

echo "=================================="
echo "套餐系统API验证"
echo "=================================="
echo ""

# 确定端口（154通常是8080，245可能不同）
PORT=${1:-8080}
API_URL="http://localhost:$PORT/api/admin/subscription-plans"

echo "API端点: $API_URL"
echo ""

# 检查服务是否运行
if ! curl -s --connect-timeout 5 http://localhost:$PORT/health > /dev/null 2>&1; then
    echo "❌ 错误: 网关服务未运行或端口 $PORT 未响应"
    echo "   请确保服务已启动"
    exit 1
fi

echo "✓ 网关服务运行中"
echo ""

# 获取admin token（从环境变量或服务配置）
if [ -z "$ADMIN_TOKEN" ]; then
    echo "⚠️  警告: ADMIN_TOKEN环境变量未设置"
   echo "   尝试从其他位置获取..."
    
    # 尝试从正在运行的进程环境变量中获取
    GATEWAY_PID=$(ps aux | grep llm-gateway-go | grep -v grep | head -1 |awk '{print $2}')
    if [ -n "$GATEWAY_PID" ]; then
       ADMIN_PASSWORD=$(cat /proc/$GATEWAY_PID/environ 2>/dev/null | tr '\0' '\n' | grep LLM_GATEWAY_ADMIN_PASSWORD= | cut -d= -f2)
       if [ -n "$ADMIN_PASSWORD" ]; then
     echo "✓从运行进程获取到admin凭证"
  fi
   fi
    
    if [ -z "$ADMIN_PASSWORD" ]; then
        echo "❌ 错误: 无法获取admin凭证"
       echo "   请设置ADMIN_TOKEN环境变量后再运行"
  echo ""
     echo "   export ADMIN_TOKEN='<your-admin-jwt-token>'"
 echo "  bash $0"
 exit 1
    fi
fi

echo "Step 1: 测试未认证访问（应返回403）..."
HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" "$API_URL" || true)
if [ "$HTTP_CODE" = "403" ] || [ "$HTTP_CODE" = "401" ]; then
    echo "✓ 权限验证正常（返回 ${HTTP_CODE}）"
else
    echo "❌ 错误: 预期403/401，实际返回 $HTTP_CODE"
    FAIL_COUNT=$((FAIL_COUNT + 1))
fi
echo ""

echo "Step 2: 测试认证后访问..."
if [ -n "$ADMIN_TOKEN" ]; then
 RESPONSE=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" "$API_URL")
else
    #使用admin密码登录获取token（简化版，实际应调用登录API）
    echo "⚠️  使用密码验证模式（建议使用JWT token）"
   RESPONSE=$(curl -s --user "admin:$ADMIN_PASSWORD" "$API_URL" 2>/dev/null || echo "[]")
fi

# 检查响应是否为有效JSON
if ! echo "$RESPONSE" | jq . > /dev/null 2>&1; then
    echo "❌ 错误: API返回非JSON响应"
    echo "   响应内容: $RESPONSE"
    exit 1
fi

echo "✓ API返回有效JSON"
echo ""

echo "Step 3: 验证套餐数量..."
PLAN_COUNT=$(echo "$RESPONSE" | jq '. | length')
echo "   套餐总数: $PLAN_COUNT"

if [ "$PLAN_COUNT" -lt 5 ]; then
    echo "❌ 错误: 预期至少5个套餐，实际只有 $PLAN_COUNT 个"
    exit 1
fi

echo "✓ 套餐数量符合预期（≥5）"
echo ""

echo "Step 4: 验证套餐类型..."
echo ""
echo "$RESPONSE" | jq -r '.[] | "  [\(.id)] \(.plan_code) (\(.plan_type))"'
echo ""

# 检查必需的套餐是否存在
REQUIRED_PLANS=("basic-tokenplan" "pro-tokenplan" "enterprise-tokenplan" "payg-api")
for PLAN in "${REQUIRED_PLANS[@]}"; do
    if echo "$RESPONSE" | jq -e ".[] | select(.plan_code == \"$PLAN\")" > /dev/null 2>&1; then
      echo "✓$PLAN 存在"
    else
       echo "❌ $PLAN 缺失"
       FAIL_COUNT=$((FAIL_COUNT + 1))
   fi
done

echo ""
echo "Step 5: 验证套餐字段完整性..."

# 检查第一个套餐的必需字段
FIRST_PLAN=$(echo "$RESPONSE" | jq '.[0]')
REQUIRED_FIELDS=("id" "plan_code" "plan_type" "display_name" "billing_mode" "base_price_cents" "is_active")

for FIELD in "${REQUIRED_FIELDS[@]}"; do
    if echo "$FIRST_PLAN" | jq -e ".$FIELD" > /dev/null 2>&1; then
       echo "✓ 字段 $FIELD 存在"
    else
        echo "❌ 字段 $FIELD 缺失"
        FAIL_COUNT=$((FAIL_COUNT + 1))
fi
done

echo ""
echo "=================================="
if [ "$FAIL_COUNT" -eq 0 ]; then
    echo "✅ 验证完成"
    echo "=================================="
    echo ""
    echo "套餐系统API完全正常，可供使用！"
    echo ""
    echo "示例API调用:"
    echo ""
    echo "# 获取所有套餐"
    echo "curl -H 'Authorization: Bearer <token>' $API_URL"
    echo ""
    echo "# 获取tokenplan类型套餐"
    echo "curl -H 'Authorization: Bearer <token>' '$API_URL?type=tokenplan'"
    echo ""
    echo "# 获取套餐详情"
    echo "curl -H 'Authorization: Bearer <token>' '$API_URL/1'"
    echo ""
    exit 0
fi

# ★ L417 轮：★ 此前这里无条件 `echo "✅ 验证完成"` ＋ 退出 0 ⇒ ★ 带着 ❌ 也报绿（★ 半哑弹 ★）
echo "❌ 验证失败（失败项 $FAIL_COUNT 个）"
echo "=================================="
echo ""
echo "失败项见上方 ❌ 标记（★ 每处都已计入 FAIL_COUNT ★）"
echo ""
exit 1
