export default {

  channel: { all: "All", system: "System", audit: "Audit" },  title: "Live logs",
  subtitle: "Records held in the ring buffer",
  filters: {
    level: "Level",
    scope: "Scope",
    keyword: "Keyword",
    keywordPlaceholder: "Search log text",
    channel: "Channel",
    follow: "Follow",
  },
  stream: {
    live: "Live",
    paused: "Paused",
    reconnecting: "Reconnecting",
    closed: "Disconnected",
  },
  empty: "No entries",
  columns: {
    time: "Time",
    level: "Level",
    scope: "Scope",
    message: "Message",
  },
};
