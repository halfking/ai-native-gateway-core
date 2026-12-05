// Auto-translated draft (zh-TW/ja-JP) · 2026-07-02 · please review
// Updated to include settings.compression.* for Headroom modes (2026-07-02).
// settings.ts — SettingsView 文案。命名空間：category / list / detail / editor / docs / errors。
// 技術欄位名（JSON / RPM / TPM / WebSocket 等）保持不譯。
export default {
  envVars: {
    category: {
      infrastructure: '基礎設施',
      security: '資安',
      server: '伺服器',
      logging: '日誌',
      upstream: '上游服務',
      timeout: '逾時',
      session: '會話管理',
      authentication: '認證',
      config: '配置檔',
      network: '網路',
      features: '功能開關',
      other: '其餘類別',
    },
    categoryAll: '全部類別',
    loadFailed: '載入環境變數失敗',
    title: '環境變數',
    hint: '閘道程序執行時的 CASDOOR_*/LLM_GATEWAY_* 等環境變數（敏感值打碼）',
    colKey: '變數名',
    colValue: '設定值',
    colCategory: '類別',
    colDescription: '說明',
    sensitive: '敏感資訊',
    notSet: '（未設定）',
    configFile: '設定檔',
    fileExists: '檔案存在',
    fileNotExists: '檔案不存在',
    collectedAt: '採集時間',
  },
  category: {
    all: '全部',
    compression: '壓縮',
    rateLimit: '限流',
    timeout: '逾時',
    retry: '重試與逾時',
    routing: '路由',
    session: '會話',
    security: '資安',
    outputCompliance: '輸出合規',
    circuitBreaker: '熔斷',
    loopGuard: '循環守衛',
    general: '其他',
  },
 list: {
 count: '共 {n}個設定',
 empty: '該類別暫無設定',
 colSetting: '設定',
 colCurrentValue: '目前值',
 colSource: '來源',
 colDanger: '危險',
 },
  dangerLevel: {
    note: '🟡 注意',
    warn: '🟠 警告',
    danger: '🔴 危險',
  },
  detail: {
 tenantScopedTitle: '租戶級設定',
 tenantScopedBody: '此設定作用於單一租戶，無法在系統級設定。請前往租戶管理頁面為特定租戶配置此項。',
 type: '類型',
 currentValue: '目前值',
 defaultValue: '預設值',
 options: '選項',
 dangerLevel: '危險等級',
 hotReload: '熱重載',
 noRequiresRestart: '否（需重啟）',
 observability: '觀察點',
 detectField: '識別欄位 {key}',
 emptyHint: '←從左側選擇一個設定查看詳情',
    errors: {
      loadListFailed: '設定列表沒能載入出來，請重試',
      loadDetailFailed: '設定詳情沒能載入出來，請重試',
      saveFailed: '設定沒能儲存，請重試',
      rollbackFailed: '回滾沒能完成，請重試',
      invalidNumber: '請輸入有效的數字',
    },
  },
  editor: {
 newValue: '新值',
 aliasPlaceholder: '輸入別名後按 Enter',
 aliasHint: '將儲存為逗號字串，立即熱更新到工作階段別名擷取。',
 aliasPreviewTitle: '範例請求預覽',
 stringPlaceholder: '輸入字串值',
 jsonPlaceholder: '輸入 JSON 格式的值',
 jsonHint: '複雜類型請使用 JSON 格式',
 rollback: '回復',
    rollbackConfirm: '確認回滾 {key} 到上次的值？',

    enabledText: '啟用',
    disabledText: '停用',
    saving: '儲存中…',
    save: '儲存',
  },
  compression: {
    enumLabels: {
      off: '0 - 關閉 (off)',
      auto: '1 - 自動閾值 (auto_threshold)',
      on4xx: '2 - 4xx時壓縮 (on_4xx)',
      smart: '智慧壓縮 (smart)',
      aggressive: '激進壓縮 (aggressive)',
    },
    enumDescriptions: {
      off: '完全關閉訊息壓縮功能',
      auto: '當訊息長度超過context window閾值時自動壓縮',
      on4xx: '收到4xx錯誤（如context_length_exceeded）時觸發壓縮並重試',
    },
    strategyEnum: {
      naive: 'naive - 樸素壓縮',
      smart: 'smart - 智慧壓縮',
      adaptive: 'adaptive - 自適應壓縮',
    },
  },
 gateway: {
 modeEnum: {
 simple: 'simple - 簡易模式',
 expert: 'expert - 專家模式',
 },
 recommended: '（推薦）',
 modeDescriptions: {
 simple: '簡易模式：首頁是接入清單，專家功能收在「進階」組',
 expert: '專家模式：完整導航與全部頁面（目前預設）',
 },
 },
 timezone: {
    hint: '時區決定所有時間範圍的統計口徑與顯示（日切、報表、日誌查詢），預設東8區。儲存後立即生效。',
    currentNow: '目前生效時區偏移：{offset}',
  },
  search: {
    placeholder: '搜尋設定：鍵名 / 說明 / 分類…',
  },
  basicConfig: {
    toggle: '基礎設定',
    hotReload: '熱生效',
    group: {
      identity: '識別與外觀',
      storage: '儲存',
      schedules: '週期任務',
    },
    entry: {
      displayName: '閘道顯示名稱',
      skin: '預設外觀主題',
      timezone: '系統時區',
      gatewayMode: '執行模式',
      attachmentUrl: '附件公開存取網域',
      attachmentDir: '附件儲存目錄',
      rollupHour: '對帳彙整鐘點（UTC）',
    },
    skin: {
      auto: '跟隨系統',
      light: '淺色',
      dark: '深色主題',
    },
    infraTitle: '基礎設施（唯讀）',
    infraHint: '以下為啟動期環境設定的執行實況，變更需重啟服務後生效；憑證類資訊不在頁面顯示。',
    infraNotConfigured: '未設定',
    infraNotSet: '未設定',
    infra: {
      instance: '實例識別碼',
      redis: 'Redis 快取服務',
      database: '資料庫',
      cacheDir: '快取目錄（env）',
      attachmentDir: '附件目錄（env）',
    },
  },
  docs: {
    compressionModeTitle: '📖 壓縮模式詳解',
    compressionModeContent: `<p><strong>壓縮模式</strong>控制系統如何處理超長對話上下文：</p>
<ul>
  <li><code>0 (off)</code> - 關閉壓縮，當上下文超限時直接返回錯誤</li>
  <li><code>1 (auto_threshold)</code> - 預判模式，當訊息長度接近模型的context window時主動壓縮</li>
  <li><code>2 (on_4xx)</code> - 回應式模式，收到4xx錯誤後壓縮並重試【推薦】</li>
</ul>
<p class="docs-note">💡 <strong>推薦使用模式2</strong>：僅在必要時壓縮，避免不必要的效能開銷</p>`,
    cacheEnabledTitle: '📖 會話快取詳解',
    cacheEnabledContent: `<p><strong>會話快取</strong>控制是否啟用L1/L2/L3三級快取：</p>
<ul>
  <li><strong>L1</strong> - 記憶體快取（最快）</li>
  <li><strong>L2</strong> - Redis快取（中等）</li>
  <li><strong>L3</strong> - 資料庫快取（最慢）</li>
</ul>
<p class="docs-note">⚠️ 關閉後所有會話狀態將不被儲存，影響上下文連續性</p>`,
    formatConversionTitle: '📖 格式轉換詳解',
    formatConversionContent: `<p><strong>格式轉換</strong>允許不同協定之間的請求格式自動轉換：</p>
<ul>
  <li><strong>Q2路徑</strong>：Anthropic格式 → OpenAI模型</li>
  <li><strong>Q3路徑</strong>：OpenAI格式 → Anthropic模型</li>
</ul>
<p class="docs-note">💡 支援Provider級別覆寫，可針對特定供應商停用轉換</p>`,
    rateLimitRpmTitle: '📖 RPM限流詳解',
    rateLimitRpmContent: `<p><strong>RPM (Requests Per Minute)</strong> 限制每個租戶每分鐘的請求次數：</p>
<ul>
  <li>適用於粗粒度的流量控制</li>
  <li>基於滑動視窗演算法，精確到秒級</li>
  <li>超限後返回429狀態碼</li>
</ul>
<p class="docs-note">⚠️ <strong>租戶級設定</strong>：此設定需要指定tenant_id，在租戶管理頁面設定</p>`,
    rateLimitConcurrentTitle: '📖 並行限流詳解',
    rateLimitConcurrentContent: `<p><strong>並行限流</strong>限制每個租戶同時處理的請求數量：</p>
<ul>
  <li>適用於保護系統資源，防止單一租戶佔用過多連線</li>
  <li>基於計數器實作，回應速度快</li>
  <li>超限後排隊或返回429</li>
</ul>
<p class="docs-note">⚠️ <strong>租戶級設定</strong>：此設定需要指定tenant_id，在租戶管理頁面設定</p>`,
  },
  billingWindowQuota: {
    // 視窗類型標題
    fiveHourTitle: '5小時視窗配額',
    weeklyTitle: '週視窗配額',
    monthlyTitle: '月視窗配額',
    
    // 視窗類型簡稱
    fiveHour: '5小時視窗',
    weekly: '週視窗',
    monthly: '月視窗',
    
    // 表單欄位
    limitCredits: '配額上限（credits）',
    overagePolicy: '超額策略',
    policyBill:'計費（繼續服務並計費）',
    policyWarn: '警告（允許超額但記錄）',
    policyBlock: '阻斷（拒絕請求）',
    
    // 策略枚舉標籤
    billLabel: '計費',
    warnLabel: '警告',
    blockLabel: '阻斷',
    
    // 策略說明
    billHint: '允許超額使用，收取額外費用',
    warnHint: '允許超額使用，記錄警告資訊',
    blockHint: '達到配額上限時拒絕請求',
    
    // 狀態顯示
    remaining: '剩餘配額',
    used: '已使用',
    total: '總配額',
    utilization: '使用率',
    periodStart: '視窗開始時間',
    periodEnd: '視窗結束時間',
    currentPeriod: '目前視窗',
    
    // 提示資訊
    unlimitedHint: '設定為0表示不限制',
    currentWindowHint: '目前視窗：{start} ~ {end}',
    noLimitSet: '未設定限額',
    
    // 按鈕和操作
    edit: '編輯',
    save: '儲存',
    cancel: '取消',
    
    // 訊息提示
    saveSuccess: '視窗配額設定已儲存',
    saveFailed: '儲存視窗配額設定失敗',
    
    // 錯誤資訊
    invalidLimit: '配額上限必須為非負數',
    invalidPolicy: '請選擇有效的超額策略',
    
    // 額外欄位
    title: '帳單視窗配額',
    description: '設定租戶帳單視窗配額規則',
    noData: '暫無配額資料',
  },
}
