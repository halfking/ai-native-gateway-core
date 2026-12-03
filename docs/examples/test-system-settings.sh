#!/bin/bash

# 测试系统配置管理API的脚本

set -e

BASE_URL="http://192.168.31.211:8781"
API_KEY="ops_460106dd1073b2f226b6ade921a30d2d024fd83e9571d45ba339df976d39ab5c"

echo "================================"
echo "测试系统配置管理API"
echo "================================"

# 1. 获取所有配置
echo ""
echo "1️⃣  获取所有系统配置..."
curl -s -H "Authorization: Bearer $API_KEY" \
  "$BASE_URL/api/admin/settings/all" | jq '.settings | keys[0:3]' || echo "⚠️ 获取失败"

# 2. 验证配置
echo ""
echo "2️⃣  验证日志级别配置..."
curl -s -X POST -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"setting":"log_level","config":{"log_level":"debug"}}' \
  "$BASE_URL/api/admin/settings/validate" | jq . || echo "⚠️ 验证失败"

# 3. 浏览文件系统
echo ""
echo "3️⃣  浏览 /data 目录..."
curl -s -H "Authorization: Bearer $API_KEY" \
  "$BASE_URL/api/admin/fs/browse?path=/data" | jq '{
    current_path: .current_path,
    items_count: (.items | length),
    disk_space: .disk_space | {used_percent, available}
  }' || echo "⚠️ 浏览失败"

# 4. 更新配置（尝试）
echo ""
echo "4️⃣  更新日志级别配置为 'debug'..."
curl -s -X PUT -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"value":"debug"}' \
  "$BASE_URL/api/admin/settings/log_level" | jq . || echo "⚠️ 更新失败"

# 5. 创建目录（尝试）
echo ""
echo "5️⃣  创建测试目录 /tmp/test_settings..."
curl -s -X POST -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"path":"/tmp/test_settings","recursive":false}' \
  "$BASE_URL/api/admin/fs/mkdir" | jq . || echo "⚠️ 创建失败"

echo ""
echo "================================"
echo "✅ 测试完成"
echo "================================"
