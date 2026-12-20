export default {

  channel: { all: "全部", system: "系统", audit: "审计" },  title: "实时日志",
  subtitle: "环形缓冲内的事件记录",
  filters: {
    level: "级别",
    scope: "范围",
    keyword: "关键字",
    keywordPlaceholder: "搜索日志内容",
    channel: "类型",
    follow: "自动滚动",
  },
  stream: {
    live: "实时",
    paused: "已暂停",
    reconnecting: "重连中",
    closed: "连接已关闭",
  },
  empty: "暂无日志",
  columns: {
    time: "时间",
    level: "级别",
    scope: "范围",
    message: "内容",
  },
};
