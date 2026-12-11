#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""插件管理键族（列表/卡片/健康面板/管理页）的 i18n 种子表 + 注入器。

为什么留这个脚本（2026-12-12 12h 审计轮）：
  · 新增键要同时进 **8 个 locale**（zh-CN / zh-TW / en-US / de-DE / es-ES / fr-FR / ja-JP / ar-SA），
    逐个手抄极易漏语种 ⇒ localeKeyParity 门（双向平价）会红；
  · 键表集中在这里 ⇒ 新增语种只需在本表加一列、跑一次脚本。

用法：
    python3 scripts/i18n-plugin-keys-seed.py          # 注入（已注入过的 locale 会跳过）
    python3 scripts/i18n-plugin-keys-seed.py --check  # 只报差异，不写盘

★ 注入位置：`export default {` 之后（不闭合对象 —— 原文件尾部带着既有键与闭合的 "}"）。
★ 翻译取舍（写基线时用到的口径）：
  · de-DE「Version」「Details」、es-ES「Error」、fr-FR「Version」与 en-US **逐字相同** ——
    这是德/西/法的**正译**（同源词），不是「没翻」⇒ localeValueQuality 的 untranslated
    棘轮为此显式调高（理由写在 src/i18n/localeValueBaseline.json 的 baselineRaiseReason）。
  · zh-TW 与 zh-CN 对「核心/版本/可用/已停用/健康/已停止/全部」**本就没有**繁简差异
    ⇒ sameAsSource.zh-TW 棘轮同样显式调高（同上）。
"""
import io
import os
import re
import sys

CHECK_ONLY = "--check" in sys.argv

ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
LOCALES_DIR = os.path.join(ROOT, "src", "locales")

LOCALES = ["ar-SA", "de-DE", "en-US", "es-ES", "fr-FR", "ja-JP", "zh-CN", "zh-TW"]

# key -> {locale: value}
T = {
    "essential": {
        "zh-CN": "核心", "zh-TW": "核心", "en-US": "Essential", "de-DE": "Erforderlich",
        "es-ES": "Esencial", "fr-FR": "Essentiel", "ja-JP": "必須", "ar-SA": "أساسي",
    },
    "version": {
        "zh-CN": "版本", "zh-TW": "版本", "en-US": "Version", "de-DE": "Version",
        "es-ES": "Versión", "fr-FR": "Version", "ja-JP": "バージョン", "ar-SA": "الإصدار",
    },
    "details": {
        "zh-CN": "详情", "zh-TW": "詳情", "en-US": "Details", "de-DE": "Details",
        "es-ES": "Detalles", "fr-FR": "Détails", "ja-JP": "詳細", "ar-SA": "التفاصيل",
    },
    "status.available": {
        "zh-CN": "可用", "zh-TW": "可用", "en-US": "Available", "de-DE": "Verfügbar",
        "es-ES": "Disponible", "fr-FR": "Disponible", "ja-JP": "利用可能", "ar-SA": "متاح",
    },
    "status.disabled": {
        "zh-CN": "已停用", "zh-TW": "已停用", "en-US": "Disabled", "de-DE": "Deaktiviert",
        "es-ES": "Deshabilitado", "fr-FR": "Désactivé", "ja-JP": "無効", "ar-SA": "معطّل",
    },
    "status.error": {
        "zh-CN": "错误", "zh-TW": "錯誤", "en-US": "Error", "de-DE": "Fehler",
        "es-ES": "Error", "fr-FR": "Erreur", "ja-JP": "エラー", "ar-SA": "خطأ",
    },
    "list.searchPlaceholder": {
        "zh-CN": "搜索插件", "zh-TW": "搜尋外掛", "en-US": "Search plugins",
        "de-DE": "Plugins suchen", "es-ES": "Buscar plugins",
        "fr-FR": "Rechercher des plugins", "ja-JP": "プラグインを検索",
        "ar-SA": "البحث عن الإضافات",
    },
    "list.filterAll": {
        "zh-CN": "全部", "zh-TW": "全部", "en-US": "All", "de-DE": "Alle",
        "es-ES": "Todos", "fr-FR": "Tous", "ja-JP": "すべて", "ar-SA": "الكل",
    },
    "list.filterEnabled": {
        "zh-CN": "已启用", "zh-TW": "已啟用", "en-US": "Enabled", "de-DE": "Aktiviert",
        "es-ES": "Activados", "fr-FR": "Activés", "ja-JP": "有効", "ar-SA": "مفعّلة",
    },
    "list.filterDisabled": {
        "zh-CN": "已停用", "zh-TW": "已停用", "en-US": "Disabled", "de-DE": "Deaktiviert",
        "es-ES": "Deshabilitados", "fr-FR": "Désactivés", "ja-JP": "無効", "ar-SA": "معطّلة",
    },
    "list.empty": {
        "zh-CN": "暂无插件", "zh-TW": "暫無外掛", "en-US": "No plugins yet",
        "de-DE": "Noch keine Plugins", "es-ES": "Todavía no hay plugins",
        "fr-FR": "Aucun plugin pour le moment", "ja-JP": "プラグインがまだありません",
        "ar-SA": "لا توجد إضافات بعد",
    },
    "list.loadFailed": {
        "zh-CN": "加载插件列表失败", "zh-TW": "載入外掛清單失敗",
        "en-US": "Failed to load the plugin list",
        "de-DE": "Plugin-Liste konnte nicht geladen werden",
        "es-ES": "No se pudo cargar la lista de plugins",
        "fr-FR": "Échec du chargement de la liste des plugins",
        "ja-JP": "プラグイン一覧の読み込みに失敗しました",
        "ar-SA": "فشل تحميل قائمة الإضافات",
    },
    "list.enableSuccess": {
        "zh-CN": "插件已启用", "zh-TW": "外掛已啟用", "en-US": "Plugin enabled",
        "de-DE": "Plugin aktiviert", "es-ES": "Plugin activado", "fr-FR": "Plugin activé",
        "ja-JP": "プラグインを有効にしました", "ar-SA": "تم تفعيل الإضافة",
    },
    "list.disableSuccess": {
        "zh-CN": "插件已停用", "zh-TW": "外掛已停用", "en-US": "Plugin disabled",
        "de-DE": "Plugin deaktiviert", "es-ES": "Plugin desactivado",
        "fr-FR": "Plugin désactivé", "ja-JP": "プラグインを無効にしました",
        "ar-SA": "تم تعطيل الإضافة",
    },
    "list.toggleFailed": {
        "zh-CN": "切换插件状态失败", "zh-TW": "切換外掛狀態失敗",
        "en-US": "Failed to switch the plugin state",
        "de-DE": "Plugin-Status konnte nicht umgeschaltet werden",
        "es-ES": "No se pudo cambiar el estado del plugin",
        "fr-FR": "Échec du changement d'état du plugin",
        "ja-JP": "プラグイン状態の切り替えに失敗しました",
        "ar-SA": "فشل تبديل حالة الإضافة",
    },
    "list.viewDetails": {
        "zh-CN": "查看 {name} 详情", "zh-TW": "查看 {name} 詳情",
        "en-US": "View details of {name}", "de-DE": "Details von {name} anzeigen",
        "es-ES": "Ver detalles de {name}", "fr-FR": "Voir les détails de {name}",
        "ja-JP": "{name} の詳細を表示", "ar-SA": "عرض تفاصيل {name}",
    },
    "health.total": {
        "zh-CN": "插件总数", "zh-TW": "外掛總數", "en-US": "Total plugins",
        "de-DE": "Plugins insgesamt", "es-ES": "Total de plugins",
        "fr-FR": "Total des plugins", "ja-JP": "プラグイン総数",
        "ar-SA": "إجمالي الإضافات",
    },
    "health.enabled": {
        "zh-CN": "已启用", "zh-TW": "已啟用", "en-US": "Enabled", "de-DE": "Aktiviert",
        "es-ES": "Activados", "fr-FR": "Activés", "ja-JP": "有効", "ar-SA": "مفعّلة",
    },
    "health.disabled": {
        "zh-CN": "已停用", "zh-TW": "已停用", "en-US": "Disabled", "de-DE": "Deaktiviert",
        "es-ES": "Deshabilitados", "fr-FR": "Désactivés", "ja-JP": "無効",
        "ar-SA": "معطّلة",
    },
    "health.errorCount": {
        "zh-CN": "错误数", "zh-TW": "錯誤數", "en-US": "Errors", "de-DE": "Fehler",
        "es-ES": "Errores", "fr-FR": "Erreurs", "ja-JP": "エラー数",
        "ar-SA": "عدد الأخطاء",
    },
    "health.columnName": {
        "zh-CN": "插件名称", "zh-TW": "外掛名稱", "en-US": "Plugin name",
        "de-DE": "Plugin-Name", "es-ES": "Nombre del plugin",
        "fr-FR": "Nom du plugin", "ja-JP": "プラグイン名", "ar-SA": "اسم الإضافة",
    },
    "health.columnHealth": {
        "zh-CN": "健康", "zh-TW": "健康", "en-US": "Health", "de-DE": "Zustand",
        "es-ES": "Estado", "fr-FR": "État", "ja-JP": "状態", "ar-SA": "الحالة",
    },
    "health.healthy": {
        "zh-CN": "健康", "zh-TW": "健康", "en-US": "Healthy", "de-DE": "Gesund",
        "es-ES": "Correcto", "fr-FR": "Sain", "ja-JP": "正常", "ar-SA": "سليم",
    },
    "health.stopped": {
        "zh-CN": "已停止", "zh-TW": "已停止", "en-US": "Stopped", "de-DE": "Gestoppt",
        "es-ES": "Detenido", "fr-FR": "Arrêté", "ja-JP": "停止", "ar-SA": "متوقف",
    },
    "management.title": {
        "zh-CN": "插件管理", "zh-TW": "外掛管理", "en-US": "Plugin management",
        "de-DE": "Plugin-Verwaltung", "es-ES": "Gestión de plugins",
        "fr-FR": "Gestion des plugins", "ja-JP": "プラグイン管理",
        "ar-SA": "إدارة الإضافات",
    },
    "management.subtitle": {
        "zh-CN": "管理和配置已安装的插件", "zh-TW": "管理與設定已安裝的外掛",
        "en-US": "Manage and configure installed plugins",
        "de-DE": "Installierte Plugins verwalten und konfigurieren",
        "es-ES": "Gestionar y configurar los plugins instalados",
        "fr-FR": "Gérer et configurer les plugins installés",
        "ja-JP": "インストール済みプラグインの管理と設定",
        "ar-SA": "إدارة الإضافات المثبتة وتهيئتها",
    },
    "management.tabList": {
        "zh-CN": "插件列表", "zh-TW": "外掛清單", "en-US": "Plugin list",
        "de-DE": "Plugin-Liste", "es-ES": "Lista de plugins",
        "fr-FR": "Liste des plugins", "ja-JP": "プラグイン一覧",
        "ar-SA": "قائمة الإضافات",
    },
    "management.tabHealth": {
        "zh-CN": "健康状态", "zh-TW": "健康狀態", "en-US": "Health status",
        "de-DE": "Status", "es-ES": "Estado de salud", "fr-FR": "État de santé",
        "ja-JP": "ヘルスステータス", "ar-SA": "حالة الصحة",
    },
}

MARKER = "  // ── 插件管理（列表 / 卡片 / 健康面板 / 管理页）──"

HEADER = (
    "// ★ 2026-12-12 12h 审计轮：补齐插件管理页（列表 / 卡片 / 健康面板 / 管理页）\n"
    "// ★ 的键族。补齐前这些键在 8 个 locale 全缺 ⇒ localeKeyParity 门红、\n"
    "// ★ 且 PluginCard 的状态标签会把 'plugin.status.available' 这类**原始键路径**\n"
    "// ★ 直接渲染到界面上（vue-i18n 找不到键时回显键本身）。\n"
)


def q(s: str) -> str:
    return '"' + s.replace("\\", "\\\\").replace('"', '\\"') + '"'


def render(locale: str) -> str:
    out = [HEADER, "export default {", MARKER]
    # 顶层标量键
    for key in ("essential", "version", "details"):
        out.append("  %s: %s," % (key, q(T[key][locale])))
    # status 组
    out.append("  status: {")
    for sub in ("available", "disabled", "error"):
        out.append("    %s: %s," % (sub, q(T["status." + sub][locale])))
    out.append("  },")
    # list / health / management 组
    for group in ("list", "health", "management"):
        out.append("  %s: {" % group)
        for key, vals in T.items():
            if not key.startswith(group + "."):
                continue
            out.append("    %s: %s," % (key[len(group) + 1:], q(vals[locale])))
        out.append("  },")
    # ★ 不闭合对象：原文件 tail 里带着既有键与闭合的 "}"
    return "\n".join(out)


def main() -> int:
    changed = []
    for locale in LOCALES:
        path = os.path.join(LOCALES_DIR, locale, "plugin.ts")
        src = io.open(path, encoding="utf-8").read()
        if "plugin.status.available" in src or "  status: {" in src:
            print("skip (already patched): %s" % locale)
            continue
        m = re.search(r"^export default \{$", src, re.M)
        if not m:
            print("FAIL: no 'export default {' in %s" % path)
            return 1
        body = render(locale)
        # 保留原文件的 export default 之后的既有内容
        tail = src[m.end():]
        new = src[: m.start()] + body + tail
        if CHECK_ONLY:
            changed.append(locale + " (would patch)")
            continue
        io.open(path, "w", encoding="utf-8").write(new)
        changed.append(locale)
    print("patched: %s" % ", ".join(changed))
    return 0


if __name__ == "__main__":
    sys.exit(main())
