#!/usr/bin/env bash
# Exercise the real gate function against legal UPDATEs and invalid SETs.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixture=$(mktemp -d)
# ★★ 2026-12-01（双周审计轮 · 整链实测）：★ 退出前**先离开临时目录**再删它。
# ★ 起因：★ 本脚本 `cd "$fixture"` 之后用 EXIT trap 删掉**自己所在的目录**
# ★   ⇒ ★★ 在**可恢复删除**（★ recoverable-delete / trash 型工具链）下，
# ★ ★★ 「删除当前工作目录」会被**拒绝**（★ 工具的自我保护）⇒ ★★ 工具返回非零
# ★ ★★ ⇒ ★★ trap 的退出码成为本门的退出码 ⇒ ★★ **16 条断言全过、门却红**
# ★ ★★ （★ 本轮实测输出同时出现 `PASS … (16 cases)` 与 `FAIL (exit 64)` ⇒
# ★ ★★ **判据绿、退出码红** ⇒ ★★ 典型的「红得没有道理」）。
# ★ ⇒ ★★ 修法：★ trap 里**先 `cd` 出去再删** ⇒ ★★ 判据零变化，★ 只是别删自己的 CWD。
trap 'cd /; rm -rf "$fixture"' EXIT
mkdir -p "$fixture/sql/migrations/startup"
eval "$(sed -n '/^check_sql_set_local() {$/,/^}$/p' "$ROOT/scripts/pre-commit-check.sh")"
cd "$fixture"

expect() {
  local want="$1" input="$2" actual=0
  printf '%s\n' "$input" > sql/migrations/startup/fixture.go
  check_sql_set_local > "$fixture/result" 2>&1 || actual=$?
  if [[ "$actual" != "$want" ]]; then
    printf 'FAIL expected %s, got %s: %s\n' "$want" "$actual" "$input" >&2
    cat "$fixture/result" >&2
    exit 1
  fi
}

expect 0 'UPDATE events SET data = $1 WHERE id = $2;'
expect 0 '  "UPDATE events SET data = $1::jsonb WHERE id = $2",'
expect 0 '-- SET LOCAL app.tenant = $1;'
expect 0 'SET LOCAL app.tenant = '\''fixed'\'';'
expect 1 'SET LOCAL app.tenant = $1;'
expect 1 '  SET app.tenant = $12;'
expect 1 'db.ExecContext(ctx, "SET LOCAL app.tenant = $1", tenant)'
expect 1 'db.Exec(`SET app.tenant = $1`, tenant)'
expect 1 "EXECUTE 'SET LOCAL app.tenant = \$1';"
expect 1 'UPDATE events SET data = $1; SET LOCAL app.tenant = $2;'
expect 1 'set session app.tenant = $1;'
expect 1 '/* migration context */ SET LOCAL app.tenant = $1;'
expect 1 '/* migration context */ SET SESSION app.tenant = $1;'
expect 1 '/* migration context */ SET app.tenant = $1;'
expect 1 'BEGIN SET LOCAL app.tenant = $1; END;'
expect 1 'IF condition THEN SET LOCAL app.tenant = $1; END IF;'
printf 'PASS SQL SET placeholder contracts (16 cases)\n'
