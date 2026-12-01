// Japanese locale for SubjectModelPolicyPanel (org/user モデルアクセス制御)
export default {
  title: 'モデルアクセス制御',
  scopeOrg: '組織',
  scopeUser: 'ユーザー',
  hint: '組織レベルのポリシーはその組織の全メンバーに、ユーザーレベルのポリシーはこのユーザーにのみ適用されます。mode=deny はブラックリスト（列挙したモデルのみ拒否）、mode=allow はホワイトリスト（列挙したモデルのみ許可、空リスト=全許可）。',
  showDeleted: '削除済みを表示',
  addButton: '+ 管理対象モデルを追加',
  loading: '読み込み中…',

  table: {
    canonicalName: 'canonical_name',
    mode: 'mode',
    reason: 'reason',
    createdBy: 'created_by',
    createdAt: 'created_at',
    deletedAt: 'deleted_at',
    actions: '操作',
  },

  actions: {
    softDelete: '論理削除',
    restore: '復元',
  },

  empty: 'ポリシーなし（デフォルトですべてのモデルが許可されます）',

  batch: {
    selectedCount: '{count} 件のポリシーを選択中',
    deleteSelected: '選択項目を一括削除',
    clearSelection: '選択解除',
    selectAll: 'すべて選択（削除済みを除く）',
    deleting: '削除中…',
  },

  dialog: {
    title: '管理対象モデルを追加',
    hint: 'モデルカタログから複数選択して一括追加できます。カタログにないモデルは下で canonical_name を手動入力してください。',
    pickModels: 'モデル選択',
    pickPlaceholder: 'クリックしてモデルカタログから選択（複数可）…',
    pickTitle: '管理するモデルを選択',
    pickedCount: '追加待ち {count} 件選択済み',
    pickedAllCovered: '選択したモデルはすべて既に管理対象です（重複追加なし）',
    mode: 'ポリシーモード',
    modeDenyHint: 'deny=ブラックリスト：列挙したモデルのみ拒否',
    modeAllowHint: 'allow=ホワイトリスト：列挙したモデルのみ許可（空リスト=全許可）',
    canonicalName: '手動入力',
    canonicalNamePlaceholder: '例: minimax-m3',
    reason: 'reason',
    reasonPlaceholder: 'オプション、例: コスト管理',
    cancel: 'キャンセル',
    submit: '送信',
    submitting: '送信中…',
  },

  confirm: {
    softDelete: 'ポリシー {name} を論理削除しますか？（復元可能）',
    batchDeleteCount: '{count} 件のモデルを選択中',
  },

  error: {
    loadFailed: 'モデルポリシーの読み込みに失敗しました。再試行してください。',
    canonicalNameRequired: '上でモデルを選択するか、canonical_name を手動入力してください',
    createFailed: 'モデルポリシーの作成に失敗しました。再試行してください。',
    deleteFailed: 'モデルポリシーの削除に失敗しました。再試行してください。',
    restoreFailed: 'モデルポリシーの復元に失敗しました。再試行してください。',
    batchPartialFailed: '一部の操作に失敗しました：{detail}',
  },
}
