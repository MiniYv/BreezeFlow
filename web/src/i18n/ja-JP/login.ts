export default {
  title: "ログイン",
  subtitle: "起動時に表示されたトークンを入力してください",
  tokenLabel: "アクセストークン",
  tokenPlaceholder: "webui-token の内容",
  submit: "続行",
  submitting: "確認中",
  hint: "トークンファイルは実行ファイル隣の data フォルダにあります",
  totpLabel: "二段階認証コード",
  totpPlaceholder: "6 桁のコードを入力",
  errors: {
    empty: "トークンを入力してください",
    invalid: "トークンが正しくありません",
    network: "サービスに接続できません",
    totpRequired: "二段階認証が有効です。認証アプリの 6 桁コードを入力してください",
    totp: "コードが正しくないか期限切れです",
  },
};
