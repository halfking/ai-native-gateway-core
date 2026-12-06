// systemConfig.ts — システム設定ページ（/admin/system-config）の文言。
// 名前空間：title / desc / tabs / loadFailed / env。
// ★ 4 タブ：タイムゾーン / 環境変数 / 認証設定（このページ従来分）＋ ランタイム設定
//   （旧設定ページ SettingsView を流用：11 カテゴリ、基礎設定パネル、検索、詳細編集、巻き戻し）。
// ★ env 名前空間（2026-12-05 機密値の運用輪）：環境変数タブは各値がどのデプロイ
//   用 env ファイルに定義されているか（実パス＋行番号）、その場で編集できるかを表示し、
//   スーパーバenetrータにはマスクされた値を表示できるようにしています。
export default {
  title: 'システム設定',
  desc: 'タイムゾーン・環境変数・認証設定・ランタイム設定をまとめて管理',
  tabs: {
    timezone: 'タイムゾーン設定',
    env: '環境変数',
    auth: '認証設定',
    runtime: 'ランタイム設定',
  },
  loadFailed: 'システム設定データの読み込みに失敗しました。ランタイム設定のみ表示しています。',
  env: {
    title: '環境変数',
    total: '全 {count} 件',
    desc: 'デプロイの設定は読み取り専用で表示しています。機密値はマスクされており、スーパーバenetrータは値を表示できるほか、各値がどのデプロイ用 env ファイルに定義されているかを確認できます。',
    sensitiveGroup: '機密設定',
    sensitiveBadge: '機密',
    unset: '未設定',
    reveal: '表示',
    hide: '非表示',
    revealing: '読み込み中…',
    source: '設定場所',
    sourceUnknown: 'この環境では特定できませんでした',
    ssot: '唯一の情報源',
    managedBy: '管理元',
    directWriteOk: '直接編集できます',
    directWriteBlocked: '直接編集できません',
    reason: '直接編集できない理由',
    remediation: '正しい修正手順',
    effectiveAfter: '反映されるタイミング',
    effectiveRestart: 'サービス再起動後',
    effectiveDeploy: '次のデプロイ後',
    newValue: '新しい値',
    newValuePlaceholder: 'この環境変数の新しい値を入力してください',
    writeTargets: '書き込み対象のファイル',
    writeNotice: 'env ファイルをその場で書き換えます（先にバックアップを取ります）。実行中のプロセスは古い値を持つため、サービスを再起動すると反映されます。',
    actionUpdated: '既存の行を置き換えます',
    actionAppended: '新しい行を追加します',
    preview: 'プレビュー',
    previewing: 'プレビュー中…',
    applying: '書き込み中…',
    applied: '{where} に書き込みました。{effective}に反映されます。',
    valueRequired: '先に新しい値を入力してください',
    footer: '環境変数はデプロイ手順が供給します。変更はサービス再起動後にのみ反映され、次のデプロイで上書きされる場合があります。',
    categories: {
      database: 'データベース',
      redis: 'Redis キャッシュ',
      storage: 'ストレージ',
      server: 'サーバー',
      auth: '認証',
    },
  },
  billingWindowQuota: {
  },
}
