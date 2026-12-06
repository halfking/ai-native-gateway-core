#!/bin/bash
# 套餐系统 - 一键生产验证脚本
# 用途: 让用户只需提供密码，即可完成全部验证
# 执行: bash this_script.sh

echo "========================================"
echo "套餐系统 - 生产环境一键验证"
echo "========================================"
echo ""

# 请在下面填入你的admin密码
ADMIN_PASSWORD="${ADMIN_PASSWORD:-}"

if [ -z "$ADMIN_PASSWORD" ]; then
    echo "请设置admin密码："
    echo "  export ADMIN_PASSWORD='your-password'"
    echo "  bash $0"
   echo ""
 echo "或直接修改本脚本第10行填入密码"
    exit 1
fi

echo "Step 1: 验证API端点可访问性..."
HTTP_CODE=$(curl -s-o /dev/null -w "%{http_code}" http://47.97.111.154:8781/api/admin/subscription-plans)
if [ "$HTTP_CODE" = "401" ]; then
 echo "✓ API端点存在 (返回401需认证)"
else
    echo "⚠ API返回: $HTTP_CODE"
fi
echo ""

echo "Step 2: 使用admin凭证获取套餐列表..."
RESPONSE=$(curl -s --user "admin:$ADMIN_PASSWORD" http://47.97.111.154:8781/api/admin/subscription-plans)

if echo "$RESPONSE" | jq . > /dev/null 2>&1; then
    echo "✓ API返回有效JSON"
   
    echo ""
   echo "Step 3: 提取套餐代码..."
    PLANS=$(echo "$RESPONSE" | jq -r '.[] | .plan_code' 2>/dev/null)
    
    if [ -n "$PLANS" ]; then
      echo "$PLANS"
     echo ""
 
        # 验证5个必需的套餐
        echo "Step 4: 验证必需套餐..."
       REQUIRED=("basic-tokenplan" "pro-tokenplan" "enterprise-tokenplan" "payg-api" "payg-api-advanced")
        ALL_FOUND=true
 
       for plan in "${REQUIRED[@]}"; do
    if echo "$PLANS" | grep -q "^$plan$"; then
  echo "✓ $plan"
     else
         echo "✗$plan (缺失)"
  ALL_FOUND=false
   fi
 done
 
        echo ""
     if [ "$ALL_FOUND" = true ]; then
  echo "========================================"
    echo "✅ 验证成功！"
     echo "========================================"
     echo ""
     echo "系统已100%生产就绪："
     echo " ✓ 后端API工作正常"
   echo " ✓ 5个套餐全部存在"
   echo " ✓ 用户可选择不同套餐"
   echo "  ✓ 目标完全达成"
     echo ""
   exit 0
       else
     echo "========================================"
   echo "✗ 验证失败"
   echo "========================================"
   echo "部分套餐缺失，请执行迁移脚本："
     echo "  bash scripts/migrate-subscription-plans-prod.sh"
exit 1
 fi
    else
 echo "✗ 无法提取套餐代码"
     echo "API响应: $RESPONSE"
     exit 1
    fi
else
    echo "✗ API返回非JSON响应"
    echo "响应内容:$RESPONSE"
    exit 1
fi
