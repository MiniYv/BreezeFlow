export default {
  title: "登录控制台",
  subtitle: "输入启动时打印的访问令牌",
  tokenLabel: "访问令牌",
  tokenPlaceholder: "粘贴 webui-token 内容",
  submit: "进入",
  submitting: "验证中",
  hint: "令牌文件位于运行目录下的 data 目录",
  totpLabel: "两步验证码",
  totpPlaceholder: "输入 6 位动态码",
  errors: {
    empty: "请填写访问令牌",
    invalid: "令牌不正确",
    network: "无法连接服务",
    totpRequired: "已开启两步验证，请输入验证器中的 6 位动态码",
    totp: "动态码不正确或已失效",
  },
};
