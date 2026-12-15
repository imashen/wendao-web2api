<div align="center">

# WenDao Web2API

### 把闻道接进你熟悉的 OpenAI 工作流

**扫码一次，之后静默启动。Cookie 有效就直接用，过期才重新扫码。**

[![Go](https://img.shields.io/badge/Go-1.24%2B-00add8?style=for-the-badge&logo=go&logoColor=white)](go.mod)
[![Windows](https://img.shields.io/badge/Windows-AMD64-0078d4?style=for-the-badge&logo=windows11&logoColor=white)](../../releases/latest)
[![Linux](https://img.shields.io/badge/Linux-AMD64%20%7C%20ARM64-fcc624?style=for-the-badge&logo=linux&logoColor=black)](../../releases/latest)
[![Binary](https://img.shields.io/badge/single_binary-8_MB-17b897?style=for-the-badge)](../../releases/latest)
[![OpenAI Compatible](https://img.shields.io/badge/OpenAI-Compatible-7c5cff?style=for-the-badge)](https://platform.openai.com/docs/api-reference/chat)
[![Unofficial](https://img.shields.io/badge/status-unofficial-ffb454?style=for-the-badge)](#免责声明)

**[下载最新版本](../../releases/latest) · [快速开始](#快速开始) · [API](#api) · [Docker](#docker--多版本镜像)**

</div>

![WenDao Web2API 本地控制台](docs/screenshots/console.png)

> **当前是 `golang` 分支**，也是推荐使用版本：Windows 与 Linux 均为单文件，
> 不需要 Python、uv、Node 或额外 DLL。想看更容易阅读和修改的源码实现，可以
> 切换到 [`python`](../../tree/python) 分支。

## 快速开始

### 1. 下载对应平台

前往 **[GitHub Releases](../../releases/latest)**：

| 平台 | 下载文件 |
| --- | --- |
| Windows 10/11 AMD64 | `wendao-web2api-windows-amd64.zip` |
| Linux x86_64 | `wendao-web2api-linux-amd64.tar.gz` |
| Linux ARM64 | `wendao-web2api-linux-arm64.tar.gz` |
| 校验文件 | `SHA256SUMS.txt` |

每个压缩包已经包含对应二进制、`README.md`、`DISCLAIMER.md` 和 `LICENSE`。

### 2. 运行

**Windows：**解压后双击 `wendao-web2api.exe`。

**Linux：**

```bash
tar -xzf wendao-web2api-linux-amd64.tar.gz
cd wendao-web2api-linux-amd64
chmod +x wendao-web2api
./wendao-web2api
```

ARM64 主机把文件名中的 `amd64` 换成 `arm64`。

服务默认只监听：

```text
http://127.0.0.1:8787
```

### 3. 扫码一次

首次启动或 Cookie 失效时，会自动打开：

```text
http://127.0.0.1:8787/auth
```

用手机**学习通 App**扫码并确认。页面显示“网关已就绪”后即可关闭浏览器标签，
终端窗口保持运行。

后续启动逻辑很简单：

- **缓存仍有效**：直接进入 `Gateway ready`，不打开浏览器，不重新扫码
- **Cookie 到期或被平台拒绝**：自动重新生成二维码并打开登录页
- **二维码过期或手机取消**：自动换新码

没有桌面的 Linux 服务器可通过 SSH 隧道扫码：

```bash
ssh -N -L 8787:127.0.0.1:8787 user@server
# 然后在本机打开 http://127.0.0.1:8787/auth
```

### 4. 接入 Sub2API

| 字段 | 填写 |
| --- | --- |
| 渠道类型 | OpenAI 兼容 |
| Base URL | `http://127.0.0.1:8787/v1` |
| API Key | 默认填任意非空占位值；设置 `GATEWAY_API_KEY` 时填相同值 |
| 模型 | `wendao` |

请求里的模型名用于响应回显；实际发往闻道的模型默认是平台页面模型
`e7da8ee2-cf38-11ef-82ce-0242ac110002`，可通过 `WENDAO_MODEL_ID` 覆盖。

## 为什么选这个版本

| 你关心的 | 这个项目怎么做 |
| --- | --- |
| 启动成本 | 单文件；Windows 双击，Linux 解压即跑 |
| 登录麻烦 | 首次扫码，之后自动复用本地加密缓存 |
| 失效处理 | 本地到期检查、定时服务端验证、401/403 即时切回扫码 |
| 零配置 | 自动获取并复用默认临时工作空间与模型 |
| 凭证安全 | Windows DPAPI；Linux/Docker 使用 AES-256-GCM |
| 客户端兼容 | 流式/非流式 Chat Completions、Models、SSE usage 与结束块 |
| 本地管理 | `/auth` 控制台显示状态、到期时间、加密方式和调用地址 |
| 网络边界 | 默认只监听 `127.0.0.1`，登录管理接口只接受回环请求 |

## 平台模型能力样例

下面这个 SVG **不是在网关或 API 调用过程中生成的，也不是本网关能力的验证
结果**。它来自闻道平台本身的原生对话：在平台中直接输入一条最简单的提示词后，
由平台模型直接生成。放在 README 中只是展示平台模型本身的表现。

```text
生成一个鹈鹕骑自行车的svg
```

<div align="center">
  <img src="docs/examples/pelican-bicycle.svg"
       alt="平台模型根据简单提示词生成的鹈鹕骑自行车 SVG 动画"
       width="900">
</div>

生成结果是自包含的动画 SVG，包含鹈鹕、自行车、道路、云和围巾，并使用
`animateTransform` 实现车轮转动、交替蹬踏与风景向后流动；没有脚本、外链
图片或远程资源。

- 查看或下载：[docs/examples/pelican-bicycle.svg](docs/examples/pelican-bicycle.svg)
- 生成位置：闻道平台原生对话页面，不是本仓库网关
- 展示目的：说明平台本身具备生成可渲染、带动画 SVG 的模型能力

本仓库不用它证明网关的 SVG 转发、OpenAI 兼容性或其他实现效果。

## API

### 非流式

```powershell
curl.exe http://127.0.0.1:8787/v1/chat/completions `
  -H "Content-Type: application/json" `
  -d '{"model":"wendao","messages":[{"role":"user","content":"请只回复 OK"}]}'
```

### 流式

```powershell
curl.exe -N http://127.0.0.1:8787/v1/chat/completions `
  -H "Content-Type: application/json" `
  -d '{"model":"wendao","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"请只回复 OK"}]}'
```

流式响应遵循 OpenAI SSE：

```text
data: {"choices":[{"delta":{"role":"assistant","content":""},"finish_reason":null,...}]}
data: {"choices":[{"delta":{"content":"OK"},"finish_reason":null,...}]}
data: {"choices":[{"delta":{},"finish_reason":"stop",...}]}
data: {"choices":[],"usage":{...}}
data: [DONE]
```

### 端点

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/`、`/auth` | 本地状态控制台 |
| `GET` | `/auth/status` | 登录阶段、到期时间、加密方式；不返回 Cookie |
| `GET` | `/auth/qr.png` | 当前学习通二维码 |
| `POST` | `/auth/refresh` | 主动更换二维码 |
| `POST` | `/auth/relogin` | 切换账号并重新扫码 |
| `GET` | `/healthz` | 网关与上游配置状态 |
| `GET` | `/v1/models` | 暴露模型 `wendao` |
| `POST` | `/v1/chat/completions` | OpenAI 兼容对话 |
| `POST` | `/chat/completions` | 兼容不带 `/v1` 的客户端 |

### 消息映射

- 单条 `user` 消息原样发送。
- 多轮 `system/developer/user/assistant/tool` 按角色拼成一条闻道消息。
- 每次 API 调用使用新的 `session_id` 与 `turn_id`，避免不同调用串话。
- `text_delta.delta` 映射为 `choices[0].delta.content`。
- `input + cacheRead + cacheWrite` 映射为 `prompt_tokens`，`output` 映射为
  `completion_tokens`。
- 当前只转换文本；图片输入返回 400。闻道自己的工具和研究流程仍由平台执行。

## 登录与缓存

默认配置目录固定在程序旁边：

```text
Windows: <EXE 所在目录>\config\
Linux:   <二进制所在目录>/config/
```

首次扫码后会生成：

```text
config/auth.json
```

Windows 使用当前用户的 DPAPI；Linux 使用 AES-256-GCM，并在未注入外部密钥时
生成：

```text
config/cache.key
```

跨版本升级、多实例或 Docker 部署时，只需要保留整个 `config/` 目录。网络短暂
波动不会清掉仍可能有效的缓存；只有确认到期或被闻道拒绝才重新扫码。

每 60 秒检查本地到期时间，每 15 分钟向 `/api/user` 验证服务端状态。对话请求
先遇到 401/403 或登录失效信息时，也会立即切回扫码流程。

## Docker / 多版本镜像

`Dockerfile` 使用 Go 1.24 多阶段构建，运行时是 `debian:bookworm-slim` 的
非 root 用户 `10001:10001`，并启用只读根文件系统、移除 capabilities、健康
检查和日志轮转。

```powershell
docker compose up -d --build
```

然后打开 `http://127.0.0.1:8787/auth` 扫码。Compose 默认使用命名卷
`wendao-web2api-config` 挂载到 `/app/config`，升级镜像时继续保留该卷：

```powershell
docker compose down
$env:WENDAO_VERSION = '0.4.1'
docker compose up -d --build
```

常用覆盖变量：

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `WENDAO_VERSION` | `0.4.0` | 镜像版本与编译注入版本 |
| `WENDAO_IMAGE` | `wendao-web2api` | 镜像仓库名 |
| `WENDAO_CONTAINER_NAME` | `wendao-web2api` | 容器名 |
| `WENDAO_BIND_ADDRESS` | `127.0.0.1` | 宿主机监听地址 |
| `WENDAO_HOST_PORT` | `8787` | 宿主机端口 |
| `WENDAO_CONFIG_VOLUME` | `wendao-web2api-config` | 跨版本复用的配置卷 |
| `GATEWAY_API_KEY` | 空 | 可选的 OpenAI Bearer 鉴权 |
| `WENDAO_CACHE_KEY` | 空 | 可选的 Linux 缓存密钥 |

如果希望直接查看宿主机上的 `auth.json`，可以把卷改为 `./config:/app/config`。
Linux 宿主机需确保该目录对 UID `10001` 可写；Windows Docker Desktop 一般会
自动处理挂载权限。

## 配置

正常使用不需要配置。以下均为可选环境变量：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `WENDAO_HOST` | `127.0.0.1` | 监听地址 |
| `WENDAO_PORT` | `8787` | 本地端口 |
| `WENDAO_PUBLIC_MODEL` | `wendao` | 暴露给客户端的模型名 |
| `WENDAO_MODEL_ID` | 前端默认模型 | 覆盖实际闻道模型 ID |
| `WENDAO_WORKSPACE_ID` | 自动发现 | 固定已有工作空间 |
| `WENDAO_CONFIG_DIR` | `<程序目录>/config` | 配置、登录缓存和 Linux 密钥目录 |
| `WENDAO_AUTH_CACHE` | 空 | 兼容用：覆盖完整 `auth.json` 路径 |
| `WENDAO_CACHE_KEY` | 空 | Linux/Docker 可选的外部 32 字节 Base64 密钥 |
| `WENDAO_AUTH_CHECK_SECONDS` | `900` | 服务端登录态巡检间隔 |
| `WENDAO_QR_POLL_SECONDS` | `2` | 扫码确认轮询间隔 |
| `WENDAO_AUTO_OPEN_BROWSER` | `true` | 失效时是否自动打开登录页 |
| `WENDAO_ENABLE_CRITIQUE` | `false` | 闻道 `enable_critique` 字段 |
| `WENDAO_INCLUDE_REASONING` | `false` | 是否映射思考增量兼容字段 |
| `WENDAO_TIMEOUT_SECONDS` | `600` | 上游请求总超时 |
| `GATEWAY_API_KEY` | 空 | 可选的本地 OpenAI Bearer 鉴权 |

旧的手动凭证变量 `WENDAO_AUTHORIZATION`、`WENDAO_AUTHORIZATION_FILE` 和
`WENDAO_COOKIE` 仍兼容，但会进入手动模式并停用二维码自动刷新。

## 发布、校验与源码构建

推送 `v*` 标签后，GitHub Actions 自动构建 Windows AMD64、Linux AMD64、
Linux ARM64 和 `SHA256SUMS.txt`，随后创建或更新 GitHub Release。工作流定义
在 [`.github/workflows/release.yml`](.github/workflows/release.yml)。

校验 Windows 下载包：

```powershell
Get-FileHash .\wendao-web2api-windows-amd64.zip -Algorithm SHA256
Get-Content .\SHA256SUMS.txt
```

Linux：

```bash
sha256sum --check SHA256SUMS.txt
```

仓库中的 `dist/` 是本地 Windows 开发构建；正式使用优先下载 Release 资产。
从源码构建要求 Go 1.24 或更新版本：

```powershell
go test ./...
.\build.ps1
```

`build.ps1` 会生成 stripped Windows AMD64 可执行文件并更新
`dist/SHA256SUMS.txt`。代码结构：

| 文件 | 职责 |
| --- | --- |
| `main.go` | 入口、监听、浏览器打开 |
| `auth.go` | 二维码流程、巡检、工作空间、缓存 |
| `gateway.go` | OpenAI 协议、上游代理、SSE 转换 |
| `dpapi_windows.go` | Windows DPAPI 加解密 |
| `secret_other.go` | Linux AES-256-GCM 加解密 |
| `web.go` | 本地管理控制台 |

## 分支说明

| 分支 | 运行时 | 适合 |
| --- | --- | --- |
| `golang` | Go 标准库，单文件 | 日常使用、发布 Release、低依赖部署 |
| `python` | Python 3.12 + FastAPI + httpx + uv | 阅读协议、调试、快速修改 |

两个分支使用相同的扫码接口和 OpenAI 映射；在相同 Windows 用户下缓存格式
兼容，切换实现不需要重新扫码。详细抓包记录在
[`docs/protocol-notes.md`](docs/protocol-notes.md)。

## 安全边界

- 默认只监听 `127.0.0.1`，不要把未设置 API Key 的端口直接暴露公网。
- `/auth`、二维码和登录管理 API 只接受本机回环客户端。
- 设置 `GATEWAY_API_KEY` 后，模型接口要求 Bearer 鉴权。
- DPAPI 密文绑定当前 Windows 用户；Linux 的 `cache.key` 与密文应一起保存在
  持久化配置目录，限制目录权限。
- 本项目不收集或上传密码、验证码，也不绕过扫码确认或风控。

## 免责声明

这是一个**非官方、面向个人学习与互操作研究**的适配器，与闻道、超星、学习通
没有隶属、赞助或授权关系，也不是平台官方 SDK。

项目维护者已在 [DISCLAIMER.md 的真实开发经过](DISCLAIMER.md#项目的真实开发经过)
中保存两张脱敏的平台 AI 对话原图：

- [需求范围澄清截图](docs/evidence/web2api-origin-dialog-1.png)
- [Go/Python 输出形式澄清截图](docs/evidence/web2api-origin-dialog-2.png)

完整技术来源、使用责任、服务条款、隐私、商业化边界和责任限制以
[`DISCLAIMER.md`](DISCLAIMER.md) 为准。免责声明不构成法律豁免；公开运营或
商业化前应取得平台许可并咨询当地专业法律意见。

## License

[MIT](LICENSE) © 2026 WenDao Web2API contributors
