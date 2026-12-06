// systemConfig.ts — 系統設定統一頁（/admin/system-config）文案。
// 命名空間：title / desc / tabs / loadFailed / env。
// ★ 四個分頁：時區 / 環境變數 / 認證體系（本頁原有）＋ 執行階段設定
//   （沿用舊設定頁 SettingsView：11 類設定項、基礎設定面板、搜尋、詳情編輯、回復）。
// ★ env 命名空間（2026-12-05 敏感值治理輪）：環境變數頁現在會標出每個值寫在
//   哪個環境檔案（真實路徑＋行號）、能不能直接修改，並允許系統管理員檢視明文。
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
  env: {
    title: '環境變數',
    total: '共 {count} 項',
    desc: '此處僅以唯讀方式顯示部署設定。敏感值已遮蔽；系統管理員可檢視明文，並看到每個值實際寫在哪個環境檔案裡。',
    sensitiveGroup: '敏感設定',
    sensitiveBadge: '敏感',
    unset: '未設定',
    reveal: '檢視明文',
    hide: '隱藏明文',
    revealing: '讀取中…',
    source: '設定所在位置',
    sourceUnknown: '此部署未定位到落點',
    ssot: '唯一來源檔',
    managedBy: '維管方',
    directWriteOk: '可直接變更',
    directWriteBlocked: '無法直接變更',
    reason: '無法直接變更的原因',
    remediation: '正確的修正通道',
    effectiveAfter: '生效時機',
    effectiveRestart: '重新啟動服務後生效',
    effectiveDeploy: '重新部署後生效',
    newValue: '新數值',
    newValuePlaceholder: '請輸入此環境變數的新數值',
    writeTargets: '將要寫入的檔案',
    writeNotice: '寫入的是環境檔案的原值（寫入前會自動備份）。目前行程仍持有舊值，必須重新啟動服務才會載入。',
    actionUpdated: '改寫既有行',
    actionAppended: '附加新行',
    preview: '預覽',
    previewing: '預覽中…',
    applying: '寫入中…',
    applied: '已寫入 {where}，{effective}。',
    valueRequired: '請先填寫新數值',
    footer: '環境變數由部署流程提供，變更後需重新啟動服務才會生效，且下次部署可能覆寫它。',
    categories: {
      database: '資料庫',
      redis: 'Redis 快取',
      storage: '儲存空間',
      server: '伺服器',
      auth: '認證體系',
    },
  },
  billingWindowQuota: {
  },
}
