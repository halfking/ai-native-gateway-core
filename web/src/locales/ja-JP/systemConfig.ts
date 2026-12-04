// systemConfig.ts — システム設定ページ（/admin/system-config）の文言。
// 名前空間：title / desc / tabs / loadFailed。
// ★ 4 タブ：タイムゾーン / 環境変数 / 認証設定（このページ従来分）＋ ランタイム設定
//   （旧設定ページ SettingsView を流用：11 カテゴリ、基礎設定パネル、検索、詳細編集、巻き戻し）。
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
}
