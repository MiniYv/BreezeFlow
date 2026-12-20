export default {

  channel: { all: "すべて", system: "システム", audit: "監査" },  title: "リアルタイムログ",
  subtitle: "リングバッファ内の記録",
  filters: {
    level: "レベル",
    scope: "スコープ",
    keyword: "キーワード",
    keywordPlaceholder: "ログを検索",
    channel: "種類",
    follow: "自動スクロール",
  },
  stream: {
    live: "リアルタイム",
    paused: "停止中",
    reconnecting: "再接続中",
    closed: "切断されました",
  },
  empty: "ログがありません",
  columns: {
    time: "時刻",
    level: "レベル",
    scope: "スコープ",
    message: "内容",
  },
};
