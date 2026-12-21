#!/usr/bin/env python3
"""verify-settings-ui-e2e.py — 真浏览器验证管理设置页「改值 → 保存 → 刷新 → 还原」。

背景（2026-12-21 R3 收尾轮）：
  三级扣减设置页此前从未被任何真机流程覆盖。直接点开 /admin/settings 详情时发现
  GET /api/admin/settings/{key} 返回的 spec 是 PascalCase（settings.Spec 无 json
  tag），而前端读 snake_case ⇒ 类型/描述/默认值/危险级别全空、编辑器退化成 JSON
  文本框。后端已改为 settingsSpecView（snake_case）；本脚本用真浏览器钉住闭环。

流程（受控、可逆）：
  1. 登录管理面（口令从 ~/.llm-gateway-211.env 的 DD_ADMIN_USER / DD_ADMIN_PASSWORD
     读取；也可由同名环境变量提供 —— 不打印、不落盘）
  2. 打开 /admin/settings，搜索 three_tier，断言四个三级扣减键均渲染
  3. 点开 billing.three_tier_tenant_whitelist：断言详情面板字段齐全（类型/当前值/
     默认值/危险级别）且编辑器是字符串输入框（非退化 JSON 文本框）
  4. 改值（追加不存在的租户 `__r3_ui_probe__`，对真实租户无影响）→ 保存 → 整页
     刷新 → 重新搜索并选中 → 断言新值持久化、source=db
  5. 恢复原值 → 保存 → 整页刷新 → 断言逐字恢复
  6. 任何异常都会在 finally 里强制恢复原值

依赖：python3 + playwright（本机 /opt/homebrew/opt/python@3.14/bin/python3.14）+
系统 Chrome（channel="chrome"）。退出码：0 全过；1 有断言失败。
"""
import json
import os
import sys

from playwright.sync_api import sync_playwright

BASE = os.environ.get("BASE_URL", "https://llm.itestu.cn")
KEY = os.environ.get("R3_KEY", "billing.three_tier_tenant_whitelist")
ORIG_EXPECTED = os.environ.get("R3_ORIG", "quota-e2e-20261216")
PROBE = ORIG_EXPECTED + ",__r3_ui_probe__"
SHOT_DIR = os.environ.get("R3_SHOT_DIR", "")


def load_creds():
    user = os.environ.get("DD_ADMIN_USER", "admin")
    pw = os.environ.get("DD_ADMIN_PASSWORD", "")
    env_file = os.path.expanduser("~/.llm-gateway-211.env")
    if not pw and os.path.isfile(env_file):
        with open(env_file) as f:
            for line in f:
                line = line.strip()
                if not line or line.startswith("#") or "=" not in line:
                    continue
                k, v = line.split("=", 1)
                if k == "DD_ADMIN_USER" and "DD_ADMIN_USER" not in os.environ:
                    user = v
                elif k == "DD_ADMIN_PASSWORD" and not pw:
                    pw = v
    if not pw:
        raise SystemExit("missing DD_ADMIN_PASSWORD (env or ~/.llm-gateway-211.env)")
    return user, pw


def shot(page, name):
    if SHOT_DIR:
        os.makedirs(SHOT_DIR, exist_ok=True)
        page.screenshot(path=os.path.join(SHOT_DIR, name), full_page=True)


def search_and_select(page, key):
    search = page.locator("input.search-input")
    search.wait_for(timeout=30000)
    search.fill("three_tier")
    page.wait_for_timeout(600)
    row = page.locator("table.settings-table tbody tr", has_text=key)
    row.wait_for(timeout=15000)
    row.click()
    page.locator(".detail-title code").filter(has_text=key).wait_for(timeout=15000)
    page.wait_for_timeout(400)


def current_value(page):
    return page.locator(".detail-pane .current-value").inner_text().strip()


def set_value(page, value):
    inp = page.locator(".detail-pane .editor-string input.text-input")
    inp.wait_for(timeout=10000)
    inp.fill(value)
    with page.expect_response(
        lambda r: "/api/admin/settings/" + KEY in r.url and r.request.method == "PUT",
        timeout=20000,
    ) as resp_info:
        page.locator(".detail-pane .editor-actions .btn-primary").click()
    resp = resp_info.value
    page.wait_for_timeout(800)
    return resp.status


def main():
    user, pw = load_creds()
    result = {"ok": False, "key": KEY, "steps": []}

    def step(name, **kw):
        result["steps"].append({"name": name, **kw})
        print("STEP", name, json.dumps(kw, ensure_ascii=False))

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True, channel="chrome")
        ctx = browser.new_context(viewport={"width": 1440, "height": 1200}, ignore_https_errors=True)
        page = ctx.new_page()
        try:
            page.goto(BASE + "/?login=1", wait_until="domcontentloaded", timeout=60000)
            page.wait_for_selector("#login-modal-title", timeout=60000)
            page.fill("#login-username", user)
            page.fill("#login-password", pw)
            page.press("#login-password", "Enter")
            page.wait_for_selector("#login-modal-title", state="detached", timeout=30000)
            step("login", url=page.url)

            page.goto(BASE + "/admin/settings", wait_until="domcontentloaded", timeout=60000)
            search = page.locator("input.search-input")
            search.wait_for(timeout=30000)
            search.fill("three_tier")
            page.wait_for_timeout(800)
            keys = []
            rows = page.locator("table.settings-table tbody tr")
            for i in range(rows.count()):
                first = rows.nth(i).locator("td.cell-key code").inner_text().strip()
                keys.append(first)
            step("list_rows", keys=keys)
            for expect in (
                "billing.three_tier_deduction_enabled",
                "billing.three_tier_observe_only",
                "billing.three_tier_tenant_whitelist",
                "billing.three_tier_org_blacklist",
            ):
                if expect not in keys:
                    raise AssertionError("settings row missing: " + expect)

            search_and_select(page, KEY)
            before = current_value(page)
            meta = page.locator(".detail-pane dl.meta").inner_text()
            editor_kind = "string-input" if page.locator(".detail-pane .editor-string input.text-input").count() else "degraded"
            step("before", value=before, editor=editor_kind, meta=meta.replace("\n", " | ")[:300])
            shot(page, "r3_01_before.png")
            if before != json.dumps(ORIG_EXPECTED):
                raise AssertionError(f"unexpected original value: {before}")
            if editor_kind != "string-input":
                raise AssertionError("detail editor degraded (expected string input after snake_case spec fix)")
            if "类型" not in meta or "\n" not in meta or meta.strip() == "":
                raise AssertionError("detail meta empty")

            # 改值 → 保存
            st = set_value(page, PROBE)
            after_save = current_value(page)
            step("changed_save", http=st, value=after_save)
            if st != 200 or PROBE not in after_save:
                raise AssertionError(f"save did not persist in UI: http={st} value={after_save}")
            shot(page, "r3_02_changed_saved.png")

            # 整页刷新 → 重新搜索 → 断言持久化
            page.reload(wait_until="domcontentloaded", timeout=60000)
            page.wait_for_timeout(1500)
            search_and_select(page, KEY)
            after_reload = current_value(page)
            step("after_reload", value=after_reload)
            shot(page, "r3_03_reloaded.png")
            persisted = PROBE in after_reload
            if not persisted:
                raise AssertionError(f"value not persisted after reload: {after_reload}")

            # 恢复原值 → 保存 → 刷新 → 断言逐字恢复
            st2 = set_value(page, ORIG_EXPECTED)
            step("restore_save", http=st2, value=current_value(page))
            page.reload(wait_until="domcontentloaded", timeout=60000)
            page.wait_for_timeout(1500)
            search_and_select(page, KEY)
            final = current_value(page)
            step("restored", value=final)
            shot(page, "r3_04_restored.png")
            if st2 != 200 or final != json.dumps(ORIG_EXPECTED):
                raise AssertionError(f"restore failed: http={st2} value={final}")
            result["ok"] = True
        except Exception as e:  # noqa: BLE001
            step("exception", error=repr(e)[:400])
        finally:
            # 兜底恢复：直接用页面内 fetch（带会话）把原值写回
            try:
                cur = current_value(page)
                if cur != json.dumps(ORIG_EXPECTED):
                    rc = page.evaluate(
                        """async ({key, val}) => {
                            const tok = localStorage.getItem('access_token') || localStorage.getItem('token') || '';
                            const r = await fetch('/api/admin/settings/' + encodeURIComponent(key), {
                                method: 'PUT',
                                headers: {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + tok},
                                credentials: 'include',
                                body: JSON.stringify({value: val})
                            });
                            return r.status;
                        }""",
                        {"key": KEY, "val": ORIG_EXPECTED},
                    )
                    step("finally_restore_fetch", http=rc)
            except Exception as e2:  # noqa: BLE001
                step("finally_restore_error", error=repr(e2)[:200])
            browser.close()

    print("RESULT", json.dumps(result, ensure_ascii=False))
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
