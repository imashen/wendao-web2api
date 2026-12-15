# 闻道公开 Web 接口抓包记录

记录时间：2026-12-15。对象是当前 Edge 中已登录的 `wendao.libsp.net` 页面。
本文只保留结构和脱敏后的示例，不包含 Cookie、令牌或真实会话标识。

## 核心对话请求

```http
POST /api/workspace/chat HTTP/1.1
Host: wendao.libsp.net
Content-Type: application/json;charset=UTF-8;text/event-stream
X-Requested-With: XMLHttpRequest
login_type: front
credentials: include
Cookie: Authorization=<redacted>
```

`Accept` 应使用通用的 `*/*`（或省略）。显式发送
`Accept: text/event-stream` 时，实测闻道会返回 HTTP 200，但正文是
`Content-Type: application/json`、`code: 500` 的“无法满足 Accept HTTP 头”
错误；因此调用方必须先确认响应的 Content-Type，而不能只看状态码。

请求体：

```json
{
  "message": "请只回复 OK。不要调用工具，也不要生成报告。",
  "enable_critique": false,
  "session_id": "<uuid>",
  "turn_id": "<uuid>",
  "workspace_id": "<workspace-id>",
  "model_id": "<model-id>"
}
```

`message` 是用户文本；`session_id` 和 `turn_id` 每次调用都可使用新的 UUID。
实测 UUID v4 可被接受，接口会自动创建该临时会话，不需要先调用建会话接口。
`workspace_id` 是当前空间，`model_id` 是页面默认选中的模型。

## 认证

浏览器请求携带两个同源 HttpOnly Cookie：

- `Authorization`：主要登录凭证，Secure、SameSite=None；观察时约 70 天后过期。
- `sso_login_code`：短有效期辅助 Cookie。

只发送 `Authorization=<value>`、不发送 `sso_login_code`，用新的
`session_id`、`turn_id` 调用仍返回 HTTP 200 和完整回答。没有发现 Bearer
请求头。该 Cookie 是 HttpOnly，前端 JavaScript 不能读取，也没有在本次抓包中
观察到自动续期；过期后应重新登录并从浏览器更新网关配置。

## SSE 响应

HTTP 200，`Content-Type: text/event-stream; charset=utf-8`。每帧是
`data: <JSON>`，后跟空行。一次简短回答依次出现：

1. `agent_start`
2. `turn_start`
3. `message_update`，`assistantMessageEvent.type = text_start`
4. 零到多个 `message_update`，`assistantMessageEvent.type = text_delta`，
   文本位于 `assistantMessageEvent.delta`
5. `message_update`，`assistantMessageEvent.type = text_end`
6. `turn_end`
7. `agent_end`
8. `__done`

`turn_end.message.usage` 和最后的 `__done.usage.tokens` 提供用量。实测样本中
`input=20`、`cacheRead=39488`、`output=4`、`totalTokens=39512`，所以网关把
`input + cacheRead + cacheWrite` 映射为 `prompt_tokens`，把 `output` 映射为
`completion_tokens`。

## 网关映射

- OpenAI `messages` 被转为闻道的一条 `message`；单条用户消息原样发送，多轮
  对话则带角色标签拼接。
- 每次调用生成新的闻道会话，防止不同调用共享隐式上下文。
- `text_delta.delta` 映射为 OpenAI `choices[0].delta.content`。
- 非流式请求聚合同一键，返回标准 `chat.completion`。
- 闻道内部的工具执行、文件、工作台状态和 `toolResults` 暂不暴露为 OpenAI
  tools；它们是服务端代理流程的一部分。
- 这是平台自用前端接口，不是稳定的公开 API。接口字段、模型 ID 或 Cookie
  策略变化都可能使网关失效；平台条款和数据合规也需自行确认。

## 扫码登录链路

自动登录由闻道和超星 Passport 的公开网页接口串联，不需要读取 Edge 的
Cookie 数据库，也不需要手机号、密码或验证码：

1. `GET https://wendao.libsp.net/api/user/current_auth_link` 返回
   `data.authorization_url`，授权类型为 `PASSPORT_OAUTH2`。
2. 用同一个、保留 `JSESSIONID` 的 HTTP Cookie Jar 打开该授权地址。登录 HTML
   中含隐藏字段 `uuid`、`enc`、`fid` 和二维码图片路径。
3. `GET https://passport2.chaoxing.com/createqr?uuid=<uuid>&fid=<fid>` 返回
   JPEG 二维码。
4. `POST https://passport2.chaoxing.com/getauthstatus/v2`，表单字段为
   `enc`、`uuid`、`doubleFactorLogin=0`、`forbidotherlogin=0`。实测待扫码时
   `status=false,type="3"`；已扫码待确认时 `type="4"` 并可带昵称；确认成功后
   `status=true`。
5. 用同一个 Cookie Jar 访问授权 URL 的 `refer` 参数所指的
   `https://wendao.libsp.net/api/user/toLogin` 并跟随跳转。闻道回调设置
   `Authorization` Cookie，之后即可调用业务接口。

登录成功后用 `GET /api/user` 判断凭证是否真正对应登录用户：匿名访问会得到
`username="ip访问默认用户"`、`nick_name="IP_LOGIN_USER"`、`uid=null`，真实登录
用户的 `uid` 非空，因此不能把 HTTP 200 本身当成登录成功。

首次登录调用一次 `POST /api/workspace/acquire_temp_workspace` 取得临时工作空间
并缓存。该接口每次调用都会新建工作空间，所以未过期缓存和重新登录后的同账号
会话都要优先验证并复用已有 ID，不能每次启动都重新申请。模型 ID 来自前端
`taskSceneData` 的默认常量，当前值为 `e7da8ee2-cf38-11ef-82ce-0242ac110002`。

Passport 二维码约两分多钟失效，过期后需要重新获取。网关只轮询并显示平台
二维码，不绕过扫码确认、风控或二次验证。

2026-12-15 本次真实扫码回调签发的 `Authorization` Cookie 到期时间为
2026-12-22 20:28:19（本机时间），约 7 天；此前浏览器缓存中的旧 Cookie
观察到的剩余寿命更长。说明不同登录上下文签发的期限并不固定，因此网关保存
回调响应中的实际 `Expires` 并以其为准，不硬编码固定天数。
