package server

const universalInstallScript = `#!/bin/sh
set -eu

SERVER=""
TOKEN=""
NAME=""
GROUP="默认分组"
WITH_OOKLA="1"

while [ $# -gt 0 ]; do
  case "$1" in
    --server)
      SERVER="$2"
      shift 2
      ;;
    --token)
      TOKEN="$2"
      shift 2
      ;;
    --name)
      NAME="$2"
      shift 2
      ;;
    --group)
      GROUP="$2"
      shift 2
      ;;
    --with-ookla)
      WITH_OOKLA="1"
      shift 1
      ;;
    --no-ookla)
      WITH_OOKLA="0"
      shift 1
      ;;
    *)
      echo "未知参数: $1" >&2
      exit 1
      ;;
  esac
done

if [ "$(id -u)" -ne 0 ]; then
  echo "错误: 请使用 root 权限运行安装脚本（例如在命令前加 sudo）" >&2
  exit 1
fi

if [ -z "$SERVER" ] || [ -z "$TOKEN" ]; then
  echo "用法: sh install.sh --server https://speed.example.com --token <TOKEN> [--name 节点名] [--group 分组] [--with-ookla|--no-ookla]" >&2
  exit 1
fi

HTTP_BASE="$SERVER"
while [ "${HTTP_BASE%/}" != "$HTTP_BASE" ]; do
  HTTP_BASE="${HTTP_BASE%/}"
done
case "$HTTP_BASE" in
  wss://*) HTTP_BASE="https://${HTTP_BASE#wss://}" ;;
  ws://*)  HTTP_BASE="http://${HTTP_BASE#ws://}" ;;
esac

# Detect CPU architecture
MACHINE="$(uname -m)"
case "$MACHINE" in
  x86_64|amd64)
    AGENT_ARCH="amd64"
    OOKLA_ARCH="x86_64"
    ;;
  aarch64|arm64)
    AGENT_ARCH="arm64"
    OOKLA_ARCH="aarch64"
    ;;
  armv7l|armv7*)
    AGENT_ARCH="armv7"
    OOKLA_ARCH="armhf"
    ;;
  *)
    echo "暂不支持的架构: $MACHINE (目前支持 x86_64 / aarch64 / armv7l)" >&2
    exit 1
    ;;
esac

# Detect OS & init system (OpenWrt procd / Linux systemd / Alpine OpenRC / generic fallback)
INIT_SYS="generic"
BIN_DIR="/usr/local/bin"
CONFIG_PATH="/etc/speedhub/agent.conf"

if [ -f /etc/openwrt_release ] && [ -f /etc/rc.common ]; then
  INIT_SYS="procd"
  BIN_DIR="/usr/bin"
  CONFIG_PATH="/etc/config/speedhub-agent"
elif command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  INIT_SYS="systemd"
  BIN_DIR="/usr/local/bin"
  CONFIG_PATH="/etc/speedhub/agent.conf"
elif command -v rc-service >/dev/null 2>&1 && [ -d /etc/init.d ]; then
  INIT_SYS="openrc"
  BIN_DIR="/usr/local/bin"
  CONFIG_PATH="/etc/speedhub/agent.conf"
fi

AGENT_BIN="$BIN_DIR/speedhub-agent"
OOKLA_BIN="$BIN_DIR/speedtest"

if [ -z "$NAME" ]; then
  if [ "$INIT_SYS" = "procd" ] && command -v uci >/dev/null 2>&1; then
    NAME="$(uci -q get system.@system[0].hostname 2>/dev/null || true)"
  fi
  if [ -z "$NAME" ]; then
    NAME="$(hostname 2>/dev/null || cat /etc/hostname 2>/dev/null || echo Linux-Node)"
  fi
fi

download_file() {
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$dest" "$url"
  elif command -v uclient-fetch >/dev/null 2>&1; then
    uclient-fetch -qO "$dest" "$url"
  else
    echo "错误: 系统缺少 curl / wget / uclient-fetch，无法下载文件" >&2
    exit 1
  fi
}

echo "[1/4] 检测到环境: 架构=$MACHINE ($AGENT_ARCH) | 服务管理器=$INIT_SYS"
TMP_DIR="/tmp/speedhub-agent-install"
rm -rf "$TMP_DIR"
mkdir -p "$TMP_DIR" "$BIN_DIR"

echo "[2/4] 从管理端下载 speedhub-agent..."
download_file "$HTTP_BASE/downloads/speedhub-agent-linux-$AGENT_ARCH" "$TMP_DIR/speedhub-agent"
chmod 0755 "$TMP_DIR/speedhub-agent"

# Stop existing service before replacing binary
case "$INIT_SYS" in
  procd)
    [ -x /etc/init.d/speedhub-agent ] && /etc/init.d/speedhub-agent stop >/dev/null 2>&1 || true
    [ -x /etc/init.d/owrt-speedhub ] && /etc/init.d/owrt-speedhub stop >/dev/null 2>&1 || true
    ;;
  systemd)
    systemctl stop speedhub-agent >/dev/null 2>&1 || true
    ;;
  openrc)
    rc-service speedhub-agent stop >/dev/null 2>&1 || true
    ;;
esac

rm -f "$AGENT_BIN"
mv "$TMP_DIR/speedhub-agent" "$AGENT_BIN"

if [ "$WITH_OOKLA" = "1" ]; then
  HAS_OOKLA="0"
  for candidate in "$(command -v speedtest 2>/dev/null || true)" /usr/local/bin/speedtest /usr/bin/speedtest; do
    if [ -n "$candidate" ] && [ -x "$candidate" ]; then
      if "$candidate" --version 2>/dev/null | grep -qi "Speedtest by Ookla"; then
        HAS_OOKLA="1"
        break
      fi
    fi
  done

  if [ "$HAS_OOKLA" = "1" ]; then
    echo "[3/4] 检测到已安装官方 Ookla Speedtest CLI，跳过下载"
  else
    echo "[3/4] 通过管理端缓存下载官方 Ookla Speedtest CLI ($OOKLA_ARCH)..."
    if download_file "$HTTP_BASE/downloads/ookla/$OOKLA_ARCH" "$TMP_DIR/ookla.tgz"; then
      mkdir -p "$TMP_DIR/ookla"
      tar -xzf "$TMP_DIR/ookla.tgz" -C "$TMP_DIR/ookla"
      if [ -f "$TMP_DIR/ookla/speedtest" ]; then
        chmod 0755 "$TMP_DIR/ookla/speedtest"
        rm -f "$OOKLA_BIN"
        mv "$TMP_DIR/ookla/speedtest" "$OOKLA_BIN"
        echo "      Ookla Speedtest CLI 已安装至 $OOKLA_BIN"
      else
        echo "      警告: 解压 Ookla 压缩包未找到 speedtest 可执行文件" >&2
      fi
    else
      echo "      警告: Ookla CLI 下载失败，仍可使用 VPS 直连测速，后续可手动安装 speedtest" >&2
    fi
  fi
else
  echo "[3/4] 已跳过 Ookla Speedtest CLI 安装"
fi

echo "[4/4] 注册节点并配置开机自启服务 ($INIT_SYS)..."
"$AGENT_BIN" --enroll \
  --config "$CONFIG_PATH" \
  --server "$HTTP_BASE" \
  --token "$TOKEN" \
  --name "$NAME" \
  --group "$GROUP"

LOG_HINT=""
case "$INIT_SYS" in
  procd)
    cat << EOF > /etc/init.d/speedhub-agent
#!/bin/sh /etc/rc.common

START=95
STOP=10
USE_PROCD=1

start_service() {
	procd_open_instance
	procd_set_param command $AGENT_BIN --config $CONFIG_PATH
	procd_set_param respawn 3600 5 0
	procd_set_param stdout 1
	procd_set_param stderr 1
	procd_close_instance
}
EOF
    chmod 0755 /etc/init.d/speedhub-agent
    /etc/init.d/speedhub-agent enable
    /etc/init.d/speedhub-agent restart
    LOG_HINT="logread -e speedhub-agent"
    ;;

  systemd)
    cat << EOF > /etc/systemd/system/speedhub-agent.service
[Unit]
Description=SpeedHub Speedtest Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
Environment="PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
ExecStart=$AGENT_BIN --config $CONFIG_PATH
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable speedhub-agent >/dev/null 2>&1 || true
    systemctl restart speedhub-agent
    LOG_HINT="journalctl -u speedhub-agent -f"
    ;;

  openrc)
    cat << EOF > /etc/init.d/speedhub-agent
#!/sbin/openrc-run

name="speedhub-agent"
description="SpeedHub Speedtest Agent"
command="$AGENT_BIN"
command_args="--config $CONFIG_PATH"
command_background=true
pidfile="/run/\${RC_SVCNAME}.pid"

depend() {
	need net
	after firewall
}
EOF
    chmod 0755 /etc/init.d/speedhub-agent
    rc-update add speedhub-agent default >/dev/null 2>&1 || true
    rc-service speedhub-agent restart
    LOG_HINT="rc-service speedhub-agent status"
    ;;

  *)
    nohup "$AGENT_BIN" --config "$CONFIG_PATH" >/var/log/speedhub-agent.log 2>&1 &
    LOG_HINT="tail -f /var/log/speedhub-agent.log"
    ;;
esac

rm -rf "$TMP_DIR"
echo "=================================================="
echo "SpeedHub Agent 安装完成！"
echo "节点名称: $NAME"
echo "系统环境: $INIT_SYS ($MACHINE)"
echo "配置文件: $CONFIG_PATH"
echo "管理端:   $HTTP_BASE"
echo "查看日志: $LOG_HINT"
echo "=================================================="
`
