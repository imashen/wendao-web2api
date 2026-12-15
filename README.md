<div align="center">

# WenDao Web2API · Python Edition

**扫码一次，自动缓存登录；Cookie 有效就静默启动，过期才重新扫码。**

[![Python](https://img.shields.io/badge/Python-3.12+-3776ab?style=for-the-badge&logo=python&logoColor=white)](https://www.python.org/)
[![FastAPI](https://img.shields.io/badge/FastAPI-009688?style=for-the-badge&logo=fastapi&logoColor=white)](https://fastapi.tiangolo.com/)
[![Releases](https://img.shields.io/badge/Releases-Windows%20%26%20Linux-17b897?style=for-the-badge&logo=github)](../../releases/latest)
[![OpenAI Compatible](https://img.shields.io/badge/OpenAI-Compatible-7c5cff?style=for-the-badge)](https://platform.openai.com/docs/api-reference/chat)
[![Unofficial](https://img.shields.io/badge/status-unofficial-ffb454?style=for-the-badge)](#免责声明)

</div>

> **当前分支：`python`**，适合阅读协议与快速修改。日常使用推荐切换到
> `golang` 分支，或直接从 GitHub Releases 下载自动构建的 Windows/Linux
> 单文件程序，不需要 Python、uv 或 Go，并带有更完整的本地可视化控制台。
> 两个分支在 Windows 上使用兼容的 DPAPI 缓存格式，可以直接复用登录态。

双击 `start.bat` 即可启动。网关会：

1. 先检查本机加密缓存中的闻道 Cookie。
2. Cookie 仍然有效时直接就绪，不打开登录页，也不要求再次扫码。
3. 首次启动、Cookie 过期或服务端撤销登录时，自动打开
   `http://127.0.0.1:8787/auth`，显示学习通 App 登录二维码。
4. 扫码并确认后，自动取得 `Authorization` Cookie、默认临时工作空间和模型
   配置，随后切换为可调用状态。二维码过期会自动刷新。

不需要再手工复制 Cookie、工作空间 ID 或模型 ID。抓到的接口和登录流程见
[protocol-notes.md](protocol-notes.md)。

## 一键启动

在文件资源管理器中双击 `start.bat`，保持打开的终端窗口运行即可。脚本会用
本机已有的 `uv` 启动 Python 3.12 环境；第一次运行可能下载依赖，之后会命中
缓存。当前机器没有 `uv` 时，需先安装一次
<https://docs.astral.sh/uv/getting-started/installation/>。

首次启动会自动打开 Edge：

- 用手机**学习通 App**扫描页面二维码。
- 手机上点击确认登录。
- 页面显示“登录成功，网关已经可以使用”后可以关闭该页面，终端窗口保持运行。

后续再次双击 `start.bat`：

- Cookie 未过期且服务端仍认可：网关直接启动，不要求扫码。
- 到期前约 60 秒、服务端返回失效，或后台巡检发现登录被撤销：自动重新生成
  二维码并打开本地登录页。

凭据默认保存在源码同级的 `config` 目录：

```text
<项目目录>\config\auth.json
```

Cookie 使用 Windows DPAPI 按当前 Windows 用户加密，文件里没有明文 Cookie。
这个缓存只应在本机当前用户下使用；退出 Windows 登录或换用户后无法解密。
Docker 或多版本部署时挂载同一个 `config/` 目录即可共享登录态。扫码成功后
登录页会隐藏二维码容器并显示紧凑的完成标记，不再留下空白占位框。

## 验证

默认监听 `127.0.0.1:8787`：

```powershell
curl.exe http://127.0.0.1:8787/healthz

curl.exe http://127.0.0.1:8787/auth/status

curl.exe -N http://127.0.0.1:8787/v1/chat/completions `
  -H "Content-Type: application/json" `
  -d '{"model":"wendao","stream":true,"messages":[{"role":"user","content":"请只回复 OK"}]}'
```

默认未设置网关 API Key，因为服务只监听回环地址。若设置了
`GATEWAY_API_KEY`，上面的对话请求再添加：

```powershell
-H "Authorization: Bearer 你设置的密钥"
```

## 填入 Sub2API

- 渠道类型：OpenAI 兼容。
- Base URL：`http://127.0.0.1:8787/v1`。
- API Key：未设置 `GATEWAY_API_KEY` 时填任意非空占位值；设置了则填相同值。
- 模型：`wendao`。发往闻道的模型固定使用页面默认模型
  `e7da8ee2-cf38-11ef-82ce-0242ac110002`，可用 `WENDAO_MODEL_ID` 覆盖。

首次扫码成功时会调用一次 `/api/workspace/acquire_temp_workspace` 创建工作空间并
写入加密缓存。后续复用同一账号和未过期 Cookie 时直接复用该工作空间，不会每
次启动都新建。若登录的是另一个闻道账号，会自动为新账号取得独立工作空间。

如果 Sub2API 在 Docker 内，`127.0.0.1` 指容器自己。需把 `WENDAO_HOST` 改为
`0.0.0.0`、重新启动，并在 Sub2API 中用 `host.docker.internal:8787`；同时建议
设置 `GATEWAY_API_KEY` 并限制宿主机防火墙。扫码页 `/auth` 始终只允许本机
回环客户端访问。

## 登录页与自动刷新

- `/auth`：本地扫码页，显示等待扫码、已扫码待确认、成功或错误。
- `/auth/qr.png`：当前二维码图片。
- `/auth/refresh`：手动刷新二维码。
- `/auth/relogin`：忽略缓存，切换账号或重新扫码。
- `/auth/status`：只返回阶段、提示、账号昵称和到期时间，不返回 Cookie。

网关每 60 秒检查一次本地到期时间，每 15 分钟向 `/api/user` 验证服务端状态。
网络暂时中断不会误删仍有效的缓存；确认到期或被闻道拒绝后才会要求重新扫码。
对话接口若在两次巡检之间先收到登录失效，也会立即触发重新扫码流程。

## 配置覆盖

一键启动不需要设置任何环境变量。以下为可选高级配置：

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `WENDAO_HOST` | `127.0.0.1` | 监听地址 |
| `WENDAO_PORT` | `8787` | 端口和自动打开的本地页面端口 |
| `WENDAO_PUBLIC_MODEL` | `wendao` | 暴露给 Sub2API 的模型名 |
| `WENDAO_MODEL_ID` | 网页当前默认模型 | 覆盖实际模型 ID |
| `WENDAO_WORKSPACE_ID` | 自动获取 | 指定已有工作空间 |
| `WENDAO_CONFIG_DIR` | `<项目目录>/config` | 配置、登录缓存目录 |
| `WENDAO_AUTH_CACHE` | 空 | 兼容用：覆盖完整 `auth.json` 路径 |
| `WENDAO_AUTH_CHECK_SECONDS` | `900` | 服务端有效性巡检间隔 |
| `WENDAO_QR_POLL_SECONDS` | `2` | 扫码确认轮询间隔 |
| `WENDAO_AUTO_OPEN_BROWSER` | `true` | 仅失效时自动打开登录页 |
| `WENDAO_ENABLE_CRITIQUE` | `false` | 闻道 `enable_critique` |
| `WENDAO_INCLUDE_REASONING` | `false` | 是否映射思考增量为兼容字段 |
| `WENDAO_TIMEOUT_SECONDS` | `600` | 上游响应读取超时 |
| `GATEWAY_API_KEY` | 空 | 可选的本地 OpenAI API 鉴权 |

旧的 `WENDAO_AUTHORIZATION`、`WENDAO_AUTHORIZATION_FILE`、`WENDAO_COOKIE`
仍兼容；任一手动凭证存在时会进入手动模式，不启用二维码自动刷新。

## 行为与限制

- 单条用户消息原样发送；多轮 `messages` 按角色标签拼成一条闻道消息。
- 每次模型调用仍使用新的 `session_id` 和 `turn_id`，避免不同 API 调用共享隐式
  对话上下文。
- 只转换文本。`image_url` / `input_image` 返回 400；`tools`、`temperature`、
  `max_tokens` 等参数不透传。闻道自己的工具和深度研究流程仍由服务端执行。
- 扫码登录和后续调用都依赖闻道/超星当前的前端接口。页面改版、登录风控或条款
  变化可能使自动化失效，需要重新抓包更新。
- 不要把 `start.bat` 启动的网关直接映射到公网。远程部署至少设置
  `GATEWAY_API_KEY`，并理解本地缓存属于你的闻道账号。

## 测试

```powershell
uv run --python 3.12 --with-requirements requirements.txt --with pytest pytest -q
```

测试覆盖 OpenAI 请求/流式映射、200 非 SSE 识别，以及模拟扫码全流程：待扫码、
已扫码待确认、成功回调、DPAPI 加密、默认工作空间和“未过期缓存不重新扫码”。

## 分支与发布

- `python`：Python 3.12、FastAPI、httpx、uv；代码直观，便于调试和扩展。
- `golang`：Go 标准库实现，附本地控制台截图；推送 `v*` 标签后，GitHub
  Actions 会自动构建 Windows AMD64、Linux AMD64、Linux ARM64 压缩包和
  `SHA256SUMS.txt`，并发布到 GitHub Releases。

推荐普通用户前往 [Releases](../../releases/latest) 下载对应平台的发布包；
Python 分支保留为协议参考实现和二次开发入口。Go 发布工作流位于 `golang`
分支的 `.github/workflows/release.yml`。

扫码登录协议、SSE 字段和缓存结构的脱敏记录见
[protocol-notes.md](protocol-notes.md)。

## 免责声明

本项目是非官方、面向个人学习与互操作研究的本地适配器，与闻道、超星、学习通
没有隶属、赞助或授权关系。项目维护者在日常使用闻道工作流时，通过与平台 AI
的编程对话逐步生成、编写、测试代码，属于 AI 辅助的 vibecoding；没有使用
共享账号池、盗号工具或绕过扫码确认的程序。扫码必须由账号持有人主动确认。
它不是平台官方 SDK，也不保证不会触发条款、限流或账号处置。

使用前请阅读 [DISCLAIMER.md](DISCLAIMER.md)：确认服务条款允许这类自动化，只
处理自己有权访问的账号和数据，不转售、不共享账号、不绕过扫码确认、计费或访问
控制。免责声明不构成法律豁免；公开运营或商业化前应取得平台许可并咨询当地
专业法律意见。

## License

[MIT](LICENSE) © 2026 WenDao Web2API contributors
