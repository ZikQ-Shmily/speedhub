# SpeedHub — Linux & OpenWrt 多节点测速管理端

面向多台 **Linux 主机（Ubuntu / Debian / CentOS / Rocky / Alpine / Armbian / VPS / NAS）** 与 **OpenWrt 软路由（x86_64 / ARM64 / ARMv7）** 的集中式测速管理端。管理端以 Docker 单容器部署在公网 VPS，各节点通过 WSS 反向接入，支持远程下发 **Ookla Speedtest**（及 VPS 直连测速）指令、实时查看测速进度并将结果自动回传落库。

## 核心特性

- **Linux 与 OpenWrt 全兼容**：单个 Go 静态 Agent 配合通用 `/install.sh`，自动识别 CPU 架构（`x86_64` / `aarch64` / `armv7l`）与服务管理器：
  - 主流 Linux（Ubuntu / Debian / CentOS / Rocky / Fedora / Arch / Armbian / PVE）→ 自动配置 **`systemd`** + `/etc/speedhub/agent.conf`
  - OpenWrt 软路由 → 自动配置 **`procd`** + `/etc/config/speedhub-agent`（原生 UCI 格式）
  - Alpine Linux → 自动配置 **`OpenRC`** + `/etc/speedhub/agent.conf`
  - 其他精简 Linux / NAS → 自动后台拉起并输出日志路径
- **GitHub Actions 云端自动构建**：推送代码至 GitHub 后自动运行测试、交叉编译 `speedhub-agent`（`amd64` / `arm64` / `armv7`），并发布多架构 Docker 镜像到 GHCR，无需本地编译。
- **公网 VPS 部署友好**：内置管理员登录鉴权（bcrypt + 登录限流 + HttpOnly 签名 Cookie）、单节点独立密钥、可选 Caddy 一键自动 HTTPS/WSS。
- **反向 WSS 穿透 NAT**：节点主动连接管理端，无需目标机器拥有公网 IP 或开放端口；测速结果支持断网 `/tmp/speedhub-agent-queue` 本地缓冲与 HTTPS 自动补传。
- **内置 Ookla CLI 加速缓存**：VPS 管理端自动缓存官方 Ookla Speedtest CLI，国内节点一键接入时直接从你的 VPS 拉取 Agent 与 Ookla 程序。
- **多网卡 / 多 WAN 接口绑定与 CPU 峰值检测**：支持指定出口网卡（如 `eth0`、`ens3`、`pppoe-wan`、`wan2`、`wg0`）测速，并自动采样测速期间 CPU 峰值。
- **安全边界（零 RCE）**：Agent 严格白名单校验测速指令参数，不拼接 Shell 命令，不接受管理端下发的任意命令执行。

---

## 第一步：上传至 GitHub 自动编译镜像

在 `openwrt-speedhub` 目录执行：

```bash
git init
git add .
git commit -m "init speedhub (linux & openwrt)"
git branch -M main
git remote add origin https://github.com/ZikQ-Shmily/speedhub.git
git push -u origin main
```

推送后，打开 GitHub 仓库的 **Actions** 页面即可看到 `Build & Publish Docker Image` 自动完成：
1. `go vet` + 单元测试 + Linux / OpenWrt 多架构交叉编译验证
2. 构建并推送多架构镜像：`ghcr.io/zikq-shmily/speedhub:latest`

> **提示**：如希望 VPS 无需登录即可直接拉取镜像，请在 GitHub 仓库右侧 **Packages → speedhub → Package settings** 中将镜像可见性设为 `Public`（或先在 VPS 执行 `docker login ghcr.io`）。

---

## 第二步：在公网 VPS 使用 Docker 部署管理端

在 VPS 上准备部署目录并复制 `docker-compose.yml`、`.env.example`（如需自动 HTTPS 同时复制 `Caddyfile.example`）：

```bash
cp .env.example .env
# 编辑 .env，填写你的 GHCR_REPO、ADMIN_PASS 强密码和 PUBLIC_URL
nano .env
```

### 方式 A：使用内置 Caddy 一键自动 HTTPS / WSS（推荐公网 VPS）

```bash
cp Caddyfile.example Caddyfile
# 将 Caddyfile 中的 speed.example.com 替换为你的域名（提前解析 A 记录到 VPS）
nano Caddyfile

# 建议在 .env 中将 SPEEDHUB_PORT 改为 127.0.0.1:8080，仅通过 Caddy 443 暴露
docker compose --profile https up -d
```

### 方式 B：已有 Nginx / 宝塔 / 1Panel 反代

```bash
docker compose up -d
```

在现有 Nginx 反向代理中为 `/ws/agent` 开启 WebSocket 升级头，为 `/api/v1/events` 关闭缓冲（避免 SSE 进度条卡顿）：

```nginx
location = /ws/agent {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
}

location = /api/v1/events {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;
    proxy_cache off;
    proxy_read_timeout 3600s;
}
```

---

## 第三步：接入 Linux 或 OpenWrt 节点并测速

1. 浏览器打开管理端（如 `https://speed.example.com`），使用 `.env` 中配置的账号密码登录。
2. 进入左侧 **「节点接入」** 页面，填写节点名称和分组（如在普通用户下的 Ubuntu/Debian 可勾选 `sudo`），复制一键安装命令。
3. 在目标 **Linux 主机** 或 **OpenWrt 软路由** 终端中粘贴执行即可完成注册、安装 Ookla Speedtest CLI 并自动设置开机自启。
4. 回到 **「总览大盘」** 或 **「节点管理」**，按系统（Linux / OpenWrt）或分组筛选，单台或批量（并行 / 错峰串行）发起测速并实时查看回传结果。

## 环境变量说明

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `ADMIN_USER` | `admin` | 管理端登录用户名 |
| `ADMIN_PASS` | *(必填)* | 管理端登录密码（支持明文或 bcrypt 哈希） |
| `PUBLIC_URL` | 自动推断 | 公网访问地址，用于生成一键接入命令 |
| `SESSION_SECRET` | 自动生成 | Cookie HMAC 签名密钥，留空自动持久化在 `/data/.session_secret` |
| `DATA_RETENTION_DAYS` | `90` | 历史测速数据保留天数 |
| `DB_PATH` | `/data/speedhub.db` | SQLite 数据库文件路径 |
