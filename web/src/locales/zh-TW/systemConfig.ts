// systemConfig.ts — 系統設定統一頁（/admin/system-config）文案。
// 命名空間：title / desc / tabs / loadFailed。
// ★ 四個分頁：時區 / 環境變數 / 認證體系（本頁原有）＋ 執行階段設定
//   （沿用舊設定頁 SettingsView：11 類設定項、基礎設定面板、搜尋、詳情編輯、回復）。
export default {
  title: '系統設定',
  desc: '統一管理時區、環境變數、認證體系與執行階段設定',
  tabs: {
    timezone: '時區設定',
    env: '環境變數',
    auth: '認證設定',
    runtime: '執行階段設定',
  },
  loadFailed: '系統設定資料載入失敗，目前僅顯示執行階段設定。',
}
