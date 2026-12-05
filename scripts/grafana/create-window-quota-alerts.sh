#!/bin/bash
# Grafana告警规则自动化创建脚本
#
# 用法:
#   ./create-window-quota-alerts.sh <GRAFANA_URL> [ADMIN_TOKEN] [PROMETHEUS_DS_ID]
#   GRAFANA_ADMIN_TOKEN=<token> ./create-window-quota-alerts.sh <GRAFANA_URL>
#   ./create-window-quota-alerts.sh --apply <GRAFANA_URL> [ADMIN_TOKEN] [PROMETHEUS_DS_ID]
#
# ── 2026-12-05（12h 修订审计轮 · P0-4）：token 三处外泄 + 无演练 ⇒ 本轮修正 ──
#
#   ① token 进 curl 的 argv ⇒ 目标机上 ps 可见
#      ⇒ 现在走 `curl -K -`（配置从 stdin 进）⇒ argv 里只有 URL、没有 token。
#   ② token 被 echo 到 stdout ⇒ 进部署日志
#      ⇒ 现在任何输出都不含 token（只说「已设置」）。
#   ③ token 被写进 /tmp/grafana-api-commands.sh（默认 0644 ⇒ 同机其它用户可读）
#      ⇒ 现在写进 mktemp -d 的私有目录（0700），且【生成的脚本自己从环境变量读 token】
#      ⇒ 文件里不再含 token。
#   ④ 无 dry-run ⇒ 一步就能改写生产告警规则
#      ⇒ 现在默认【只演练、不执行】；真执行必须显式 --apply。
#
set -e

APPLY=0
if [ "${1:-}" = "--apply" ]; then
  APPLY=1
  shift
fi

GRAFANA_URL="${1:-http://localhost:3000}"
ADMIN_TOKEN="${2:-${GRAFANA_ADMIN_TOKEN:-}}"
PROMETHEUS_DS_ID="${3:-1}"  # 默认Prometheus数据源ID

if [ -z "$ADMIN_TOKEN" ]; then
  echo "❌ 错误: 未提供 ADMIN_TOKEN"
  echo "用法: $0 [--apply] <GRAFANA_URL> [ADMIN_TOKEN] [PROMETHEUS_DS_ID]"
  echo "      或: GRAFANA_ADMIN_TOKEN=<token> $0 [--apply] <GRAFANA_URL>"
  echo ""
  echo "★ 推荐用环境变量传 token：命令行参数会进 argv（目标机上 ps 可见）。"
  exit 1
fi

echo "📋 Grafana告警规则创建工具"
echo "🔗 目标: $GRAFANA_URL"
echo "📊 Prometheus DS ID: $PROMETHEUS_DS_ID"
echo "🔑 Token: 已设置（不显示、不打印、不落文件）"
echo "🧪 模式: $([ "$APPLY" -eq 1 ] && echo '★ 真执行 --apply' || echo '演练（不执行任何写操作）')"
echo ""

# curl 统一走这个包装：token 从 stdin 进（-K -），不落 argv。
# ★ 生成的 API 调用脚本也复用它 ⇒ token 永远不在 argv / 不在文件里。
grafana_curl() {
  # $1=method $2=url $3=body-file（可空）
  local method="$1" url="$2" body="${3:-}"
  local -a args=(-K - -s -f -X "$method" "$url")
  [ -n "$body" ] && args+=(-H "Content-Type: application/json" --data-binary "@$body")
  printf 'header = "Authorization: Bearer %s"\n' "$ADMIN_TOKEN" | curl "${args[@]}"
}

# 验证连接
echo "🔍 验证Grafana连接..."
if ! grafana_curl GET "$GRAFANA_URL/api/health" > /dev/null; then
  echo "❌ 无法连接到Grafana或认证失败"
  exit 1
fi
echo "✅ Grafana连接验证通过"
echo ""

# 告警规则体（ruler API 的命名空间 = billing_window_quota）
RULES_BODY='{
  "interval": "60s",
  "rules": [
    {
      "alert": "WindowQuotaHighUsage",
      "expr": "billing_window_quota_usage_ratio{job=\"llm-gateway\"} > 0.9",
      "for": "5m",
      "labels": {"severity": "warning", "component": "billing"},
      "annotations": {
        "summary": "窗口配额使用率超过 90%",
        "description": "租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额使用率为 {{ $value | humanizePercentage }}"
      }
    },
    {
      "alert": "WindowQuotaExhausted",
      "expr": "billing_window_quota_remaining_tokens{job=\"llm-gateway\"} == 0",
      "for": "1m",
      "labels": {"severity": "critical", "component": "billing"},
      "annotations": {
        "summary": "窗口配额已耗尽",
        "description": "租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额已耗尽，请及时补充"
      }
    },
    {
      "alert": "WindowQuotaWarning",
      "expr": "billing_window_quota_usage_ratio{job=\"llm-gateway\"} >= 0.7 and billing_window_quota_usage_ratio{job=\"llm-gateway\"} < 0.9",
      "for": "5m",
      "labels": {"severity": "warning", "component": "billing"},
      "annotations": {
        "summary": "窗口配额使用率接近限制",
        "description": "租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额使用率为 {{ $value | humanizePercentage }}，建议及时补充"
      }
    }
  ]
}'

# 私有临时目录（0700）⇒ 不再往 /tmp 写一个 0644、含 token 用法的文件。
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/grafana-alerts.XXXXXX")"
chmod 700 "$WORK_DIR"
cleanup() { rm -rf "$WORK_DIR"; }
trap cleanup EXIT

RULES_FILE="$WORK_DIR/rules.json"
printf '%s' "$RULES_BODY" > "$RULES_FILE"
chmod 600 "$RULES_FILE"

RULES_URL="$GRAFANA_URL/api/ruler/grafana/rules/billing_window_quota"

if [ "$APPLY" -ne 1 ]; then
  # ── 演练模式：只说明会做什么，不执行任何写操作 ──────────────────────────
  echo "🧪 演练模式（不执行任何写操作）。真正创建时会执行："
  echo ""
  echo "   POST $RULES_URL"
  echo "   body: ${RULES_FILE} (3 rules: WindowQuotaHighUsage / WindowQuotaExhausted / WindowQuotaWarning)"
  echo ""
  echo "   Authorization header: Bearer <token> (token 进 curl 的 stdin，不进 argv)"
  echo ""
  echo "   确认无误后加 --apply 重跑："
  echo "     $0 --apply '$GRAFANA_URL' '${GRAFANA_ADMIN_TOKEN:+<token>}' $PROMETHEUS_DS_ID"
  echo ""
  echo "⚠️  备选方案 (UI手工配置):"
  echo "   按照 docs/billing/grafana-alert-configuration-guide.md 指南"
  echo "   在Grafana UI中手动创建3条告警规则"
  echo ""
  exit 0
fi

echo "🚀 创建告警规则 (POST $RULES_URL)..."
if grafana_curl POST "$RULES_URL" "$RULES_FILE" > /dev/null; then
  echo "✅ 告警规则创建完成"
else
  echo "❌ 告警规则创建失败（Grafana 返回非 2xx）"
  exit 1
fi

echo ""
echo "⚠️  备选方案 (UI手工配置):"
echo "   按照 docs/billing/grafana-alert-configuration-guide.md 指南"
echo "   在Grafana UI中手动创建3条告警规则"
echo ""
