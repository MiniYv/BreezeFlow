# API 动作文档

本文件由 `cmd/genapidocs` 从 `internal/onebot/actions` 的动作注册表自动生成，请勿手动编辑。

接口总数：**84**

## 分类导航

- [QQ空间](#QQ空间)
- [信息](#信息)
- [好友](#好友)
- [消息](#消息)
- [用户](#用户)
- [申请队列](#申请队列)
- [群信息](#群信息)
- [群公告](#群公告)
- [群文件](#群文件)
- [群管理](#群管理)
- [表情](#表情)
- [调试](#调试)
- [账号](#账号)
- [call](#call)

## QQ空间

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| comment_qzone | host_uin(string, 必填) 说说作者 QQ 号<br>tid(string, 必填) 说说 ID<br>content(string, 必填) 评论内容<br>richval(string, 可选) 图片评论 richval | - | 评论说说 |
| delete_qzone_msg | tid(string, 必填) 说说 ID | - | 删除说说 |
| get_cookies | domain(string, 可选) 域名，默认 qzone.qq.com | - | 获取 QQ 空间登录 Cookies |
| get_qzone_msg_detail | uin(string, 可选) QQ 号，不填使用当前账号<br>tid(string, 必填) 说说 ID<br>num(integer, 可选) 评论条数，默认 20 | - | 获取说说详情 |
| get_qzone_msg_list | uin(string, 可选) QQ 号，不填使用当前账号<br>pos(integer, 可选) 起始位置，默认 0<br>num(integer, 可选) 条数，默认 20，上限 100 | - | 获取说说列表 |
| get_qzone_profile | uin(string, 可选) QQ 号，不填使用当前账号 | - | 获取 QQ 空间资料 |
| reply_qzone_comment | host_uin(string, 必填) 说说作者 QQ 号<br>tid(string, 必填) 说说 ID<br>content(string, 必填) 回复内容<br>comment_id(string, 必填) 评论 ID<br>comment_uin(string, 必填) 被回复者 QQ 号 | - | 回复说说评论 |
| send_qzone_msg | content(string, 必填) 说说内容<br>ugc_right(integer, 可选) 可见范围，1 所有人，4 好友，64 仅自己可见<br>target_uins(string[], 可选) 部分可见时的 QQ 号列表 | - | 发表文字说说，默认仅自己可见 |
| send_qzone_msg_full | content(string, 必填) 说说内容<br>richvals(string[], 可选) 上传图片返回的 richval 列表<br>ugc_right(integer, 可选) 可见范围，默认仅自己可见 | - | 发表带图片的说说 |
| set_qzone_like | target_uin(string, 必填) 说说作者 QQ 号<br>tid(string, 必填) 说说 ID<br>like(boolean, 可选) 是否点赞，默认 true<br>abstime(integer, 可选) 说说发布时间，秒级时间戳 | - | 给说说点赞或取消点赞 |
| set_qzone_msg_right | tid(string, 必填) 说说 ID<br>ugc_right(integer, 必填) 可见范围<br>target_uins(string[], 可选) 部分可见或不可见时的 QQ 号列表 | - | 修改说说可见范围 |
| upload_qzone_image | file(string, 必填) 本地路径、Base64、Data URI 或 HTTP 地址 | - | 上传 QQ 空间图片 |

## 信息

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| can_send_image | - | { yes } | 是否支持发送图片 |
| can_send_record | - | { yes } | 是否支持发送语音 |
| get_login_info | - | { user_id, nickname } | 当前登录账号的 uin 与昵称 |
| get_status | - | { online, good, time } | 运行状态：online 是否在线，good 会话是否健康，time 实例运行秒数 |
| get_version_info | - | { app_name, app_version, protocol_version } | 实现与协议版本 |

## 好友

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| delete_friend | user_id(integer, 可选) 好友 QQ 号，与 uid 二选一<br>uid(string, 可选) 好友 uid（u_...），与 user_id 二选一 | null | 删除好友 |
| get_friends_with_category | - | [{ category_id, category_name, friends: [{ user_id, nickname, remark }] }] | 按分组获取好友列表 |
| set_friend_add_request | flag(string, 必填) 好友请求的 flag<br>approve(boolean, 必填) true 同意，false 拒绝<br>remark(string, 可选) 同意时的备注，可选 | null | 处理好友申请，flag 来自好友请求事件 |
| set_friend_remark | user_id(integer, 必填) 好友 QQ 号<br>remark(string, 必填) 新备注 | null | 设置好友备注 |

## 消息

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| delete_msg | message_id(integer, 必填) 消息 ID | null | 撤回消息 |
| fetch_ptt_text | message_id(integer, 必填) 语音消息 ID | { text } | 语音转文字，返回转写文本 |
| get_forward_msg | message_id(integer, 可选) OneBot runtime message id<br>id(string, 可选) forward segment id or resid<br>resid(string, 可选) alias for id | { messages } | 读取合并转发节点 |
| get_group_file_url | group_id(integer, 必填) 群号<br>file_id(string, 必填) 文件 ID | {"url": http 地址} | 获取群文件下载地址 |
| get_group_msg_history（别名：get_group_history） | group_id(integer, 必填) 群号<br>count(integer, 可选) 条数，默认 20，上限 200 | {"messages": [消息对象...]}（最新在前，与实时事件同格式） | 获取群历史消息 |
| get_msg | message_id(integer, 必填) 消息 ID | 消息事件（去 post_type/self_id，附 real_id） | 获取消息 |
| get_private_file_url | file_id(string, 必填) 文件 ID | {"url": http 地址} | 获取私聊文件下载地址 |
| get_private_msg_history（别名：get_friend_msg_history） | user_id(integer, 必填) QQ 号<br>count(integer, 可选) 条数，默认 20，上限 200 | {"messages": [消息对象...]}（最新在前，与实时事件同格式） | 获取私聊历史消息 |
| send_group_forward_msg | group_id(integer, 必填) 群号<br>messages(array, 必填) OneBot forward node array | { message_id } | 发送合并转发消息 |
| send_group_msg | group_id(integer, 必填) 群号<br>message(string\|array, 必填) 消息内容<br>auto_escape(boolean, 可选) 字符串消息是否按纯文本处理 | { message_id } | 发送群消息 |
| send_msg | message(string\|array, 必填) 消息内容<br>message_type(string, 可选) group/private，可选<br>group_id(integer, 可选) 群号，与 user_id 二选一<br>user_id(integer, 可选) 目标 QQ 号<br>auto_escape(boolean, 可选) 字符串消息是否按纯文本处理 | { message_id } | 发送消息，按 message_type/group_id 自动路由群聊或私聊 |
| send_private_forward_msg | user_id(integer, 必填) 目标 QQ 号<br>messages(array, 必填) OneBot forward node array | { message_id } | 发送合并转发消息 |
| send_private_msg | user_id(integer, 必填) 目标 QQ 号<br>message(string\|array, 必填) 消息内容<br>group_id(integer, 可选) 临时会话来源群，0 表示无<br>auto_escape(boolean, 可选) 字符串消息是否按纯文本处理 | { message_id } | 发送私聊消息 |

## 用户

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| get_stranger_info | user_id(integer, 必填) QQ 号<br>no_cache(boolean, 可选) 忽略缓存（当前总是实时查询） | { user_id, nickname, sex, age } | 获取陌生人信息 |
| send_like | user_id(integer, 必填) 被点赞的 QQ 号<br>times(integer, 可选) 点赞数，默认 1，上限 10 | { succ_count } | 给某人的资料页点赞 |
| send_poke | user_id(integer, 可选) 被戳的 QQ 号；群聊时必填<br>group_id(integer, 可选) 群号，填了就是群聊戳一戳<br>target_id(integer, 可选) 被戳的人，默认同 user_id | null | 戳一戳：群里戳某个成员，或私聊戳对方 |

## 申请队列

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| get_doubt_friends_add_request | count(integer, 可选) 条数，默认 20，上限 100 | [{ flag, nick, age, sex, msg, source, reason, group_code, time, type }] | 获取可疑好友申请列表 |
| get_group_system_msg | status(string, 可选) 过滤：pending 未处理，handled 已处理，all 全部，默认 all<br>count(integer, 可选) 条数，默认 20，上限 100 | [{ request_id, type, status, group_id, group_name, requester_uid, requester_nick, message, checked }] | 获取群系统消息（加群申请、邀请等） |
| set_doubt_friends_add_request | flag(string, 必填) 申请 flag，来自 get_doubt_friends_add_request<br>approve(boolean, 必填) true 同意，false 忽略<br>remark(string, 可选) 同意时的备注，可选 | null | 处理可疑好友申请 |

## 群信息

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| get_group_at_all_remain | group_id(integer, 必填) 群号 | { can_at_all, remain_at_all_count_for_group, remain_at_all_count_for_uin } | 获取群里 @全体成员 剩余次数 |
| get_group_detail_info | group_id(integer, 必填) 群号<br>no_cache(boolean, 可选) 不使用缓存，默认 false | { ...get_group_info 字段, detail: 完整原生群资料 } | 获取群详细信息（字段比 get_group_info 更全） |
| get_group_info | group_id(integer, 必填) 群号<br>no_cache(boolean, 可选) 不使用缓存，默认 false | { group_id, group_name, group_remark, member_count, max_member_count, owner_id, group_create_time, group_level, group_memo, group_description, shut_up_all_timestamp, active_member_count, is_freeze, is_top } | 获取群信息：群名、群主、成员数、简介等 |

## 群公告

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| _get_group_notice | group_id(integer, 必填) 群号 | array of { sender_id, publish_time, message: { images, text } } | 获取群公告（message 为对象，含 images 与 text） |
| _send_group_notice | group_id(integer, 必填) 群号<br>content(string, 必填) 公告内容<br>image(string, 可选) 公告图片（本地路径或 URL），可选 | null | 发送群公告 |

## 群文件

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| create_group_file_folder | group_id(integer, 必填) 群号<br>name(string, 必填) 目录名<br>parent_id(string, 可选) 父目录 ID，默认根目录 / | { folder_id, folder_name } | 新建群文件目录 |
| get_group_files_by_folder | group_id(integer, 必填) 群号<br>folder_id(string, 必填) 目录 ID | { files: [...], folders: [...] } | 获取指定目录文件列表 |
| get_group_root_files | group_id(integer, 必填) 群号 | { files: [...], folders: [...] } | 获取群根目录文件列表 |
| move_group_file | group_id(integer, 必填) 群号<br>file_id(string, 必填) 文件 ID<br>target_folder_id(string, 可选) 目标目录 ID，默认根目录 / | null | 移动群文件 |
| upload_group_file | group_id(integer, 必填) 群号<br>file(string, 必填) 本地路径、URL、Base64 或二进制流<br>name(string, 可选) 文件名，默认取路径文件名<br>folder(string, 可选) 目标目录 ID，默认根目录 / | { file_id } | 上传群文件 |
| upload_private_file | user_id(integer, 必填) 接收者 QQ 号<br>file(string, 必填) 本地路径、URL、Base64 或二进制流<br>name(string, 可选) 文件名，默认取路径文件名 | { file_id } | 上传私聊文件 |

## 群管理

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| get_group_honor_info | group_id(integer, 必填) 群号<br>type(string, 可选) 荣誉类型，默认 all | { group_id, current_talkative, talkative_list, performer_list, legend_list, strong_newbie_list, emotion_list } | 获取群荣誉信息：龙王、群聊之火、群聊炽焰、快乐源泉等 |
| get_group_shut_list | group_id(integer, 必填) 群号 | array of { user_id, nickname, shut_up_time } | 获取群内被禁言成员列表 |
| set_group_add_request | flag(string, 必填) 加群请求的 flag<br>approve(boolean, 必填) true 同意，false 拒绝<br>reason(string, 可选) 拒绝理由，可选 | null | 处理加群请求，flag 来自事件 |
| set_group_admin | group_id(integer, 必填) 群号<br>user_id(integer, 必填) 目标 QQ 号<br>enable(boolean, 必填) true 设为管理，false 取消 | null | 设置或取消群管理员 |
| set_group_ban | group_id(integer, 必填) 群号<br>user_id(integer, 必填) 被禁言的 QQ 号<br>duration(integer, 可选) 禁言时长（秒），0 表示解除禁言 | null | 禁言群成员，duration 为 0 表示解禁 |
| set_group_card | group_id(integer, 必填) 群号<br>user_id(integer, 必填) 目标 QQ 号<br>card(string, 必填) 新名片，空串表示清除 | null | 设置群成员名片 |
| set_group_kick | group_id(integer, 必填) 群号<br>user_id(integer, 必填) 被踢的 QQ 号<br>reject_add_request(boolean, 可选) 是否拒绝此人再次加群，默认 false | null | 踢出群成员 |
| set_group_leave | group_id(integer, 必填) 群号<br>is_dismiss(boolean, 可选) 是否解散群，默认 false | null | 退出群聊，群主可解散 |
| set_group_name | group_id(integer, 必填) 群号<br>group_name(string, 必填) 新群名 | null | 修改群名称 |
| set_group_whole_ban | group_id(integer, 必填) 群号<br>enable(boolean, 必填) true 开启，false 关闭 | null | 开启或关闭全员禁言 |

## 表情

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| add_custom_face | file(string, 必填) 本地路径、HTTP(S) 地址、Base64 或 Data URI 图片<br>name(string, 可选) 文件名，缺省从路径推断 | null | 收藏一个表情（图片） |
| delete_custom_face | face_id(string, 必填) 收藏表情的 resId 或 32 位 MD5 | null | 删除收藏表情 |
| fetch_custom_face | count(integer, 可选) 数量，默认 50，上限 1000 | [{ face_id, md5, url, desc }] | 获取收藏表情列表 |
| fetch_custom_face_detail | face_id(string, 必填) 收藏表情的 resId 或 32 位 MD5 | { face_id, md5, url, desc } | 获取单个收藏表情详情 |
| modify_custom_face | face_id(string, 必填) 收藏表情的 resId 或 32 位 MD5<br>name(string, 可选) 新备注，空串清除备注 | null | 修改收藏表情备注 |
| move_custom_face_to_front | face_id(string, 必填) 收藏表情的 resId 或 32 位 MD5 | null | 把收藏表情移到最前 |
| send_custom_face | face_id(string, 必填) 收藏表情的 resId 或 32 位 MD5<br>group_id(integer, 可选) 目标群号；与 user_id 二选一<br>user_id(integer, 可选) 目标 QQ 号；与 group_id 二选一 | { message_id } | 发送收藏表情（emoji 图片），保留动图显示 |

## 调试

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| bf_api_type | action(string, 必填) 动作名 | { action, type: onebot\|bf, known } | 查询一个动作是 OneBot v11 标准还是 BreezeFlow 扩展 |
| bf_list_actions | - | { actions: [{name, category, summary, type, params, returns}] } | 列出全部动作及其参数定义，供外部适配层动态构建工具表 |
| inject_message | user_id(integer, 必填) 模拟发送者QQ号<br>message(array\|string, 必填) OneBot消息段数组或CQ字符串<br>group_id(integer, 可选) 群号；不填为私聊事件<br>nickname(string, 可选) 发送者昵称<br>message_id(integer, 可选) 自定义消息ID（可选） | {injected: true, message_id: N} | 构造一条消息事件注入真实事件流（不占消息管道，不经过QQ服务器） |

## 账号

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| get_friend_list | - | [{ user_id, nickname, remark }] | 好友列表 |
| get_group_list | - | [{ group_id, group_name, member_count, max_member_count, group_remark }] | 群列表 |
| get_group_member_info | group_id(integer, 必填) 群号<br>user_id(integer, 必填) QQ 号<br>no_cache(boolean, 可选) 不使用缓存 | { group_id, user_id, nickname, card, sex, age, area, join_time, last_sent_time, level, role, unfriendly, title, title_expire_time, card_changeable } | 群成员信息 |
| get_group_member_list | group_id(integer, 必填) 群号 | [{ group_id, user_id, nickname, card, sex, age, join_time, last_sent_time, level, role }] | 群成员列表 |
| get_online_clients | - | {"clients": [{"app_id": int, "device_name": string, "device_kind": string}]} | 获取当前账号的在线客户端列表 |
| set_input_status | user_id(integer, 可选) 私聊对象的 QQ 号（与 group_id 二选一）<br>group_id(integer, 可选) 群号（与 user_id 二选一）<br>event_type(integer, 可选) 事件类型，1 正在输入，默认 1 | null | 设置输入状态（正在输入） |
| set_online_status | status(integer, 必填) 状态码：10 在线、30 离开、40 隐身、50 忙碌、60 Q我吧、70 勿扰<br>ext_status(integer, 可选) 扩展状态码（听歌中/学习中等），默认 0<br>battery_status(integer, 可选) 电量状态 0-100，默认 100 | null | 设置在线状态 |
| set_qq_avatar | file(string, 必填) 本地路径、HTTP(S) 地址、Base64 或 Data URI 图片 | null | 修改 QQ 账号头像 |
| set_qq_profile | nickname(string, 可选) 新昵称<br>personal_note(string, 可选) 个性签名<br>sex(integer, 可选) 性别：0 未知、1 男、2 女<br>birthday(string, 可选) 生日 YYYY-MM-DD | null | 设置 QQ 资料（昵称、性别、签名、生日） |
| set_self_longnick | longnick(string, 必填) 新的个性签名内容，空串表示清除 | null | 设置个性签名（长昵称） |

## call

| 接口名 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| get_call_state | call_id(string, 必填) send_private_audio_call 返回的 call_id | call_id, user_id, direction, state, verified, raw_code, message | 查询当前通话状态 |
| hangup_call | call_id(string, 必填) send_private_audio_call 返回的 call_id | call_id, user_id, direction, state, verified, raw_code, message | 挂断当前通话（按 call_id，幂等） |
| send_private_audio_call | user_id(int64, 必填) 对方 QQ 号<br>uid(string, 可选) 对方 uid（u_...），可选；留空由 QQ 侧按 QQ 号解析<br>timeout_ms(int, 可选) 等待原生状态的超时（毫秒），默认 30000 | call_id, user_id, direction, state, verified, raw_code, message | 发起私聊语音通话（阶段 1 仅控制面：真实拉起来电，不上媒体） |

