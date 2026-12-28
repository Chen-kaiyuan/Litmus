#!/usr/bin/env bash
# Litmus 一键部署：本机交叉编译 Linux 单二进制 → 上传 → 远程重启
# 用法：
#   cp deploy/deploy.env.example deploy/deploy.env   # 填服务器信息
#   bash deploy/deploy.sh
set -euo pipefail

# ---------- 配置（可用 deploy/deploy.env 覆盖） ----------
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
# shellcheck disable=SC1091
[ -f "${SCRIPT_DIR}/deploy.env" ] && source "${SCRIPT_DIR}/deploy.env"

SERVER_IP="${SERVER_IP:?请在 deploy.env 配置 SERVER_IP}"
SSH_USER="${SSH_USER:-ubuntu}"
SSH_PORT="${SSH_PORT:-22}"
ARCH="${ARCH:-amd64}"              # 服务器为 ARM 时改 arm64
REMOTE_DIR="${REMOTE_DIR:-/opt/litmus}"
SERVICE_NAME="${SERVICE_NAME:-litmus}"

SSH_KEY="${SSH_KEY:-}"
SSH_OPTS=(-p "${SSH_PORT}" -o StrictHostKeyChecking=accept-new)
SCP_OPTS=(-P "${SSH_PORT}" -o StrictHostKeyChecking=accept-new)
if [ -n "${SSH_KEY}" ]; then
  SSH_OPTS+=(-i "${SSH_KEY}")
  SCP_OPTS+=(-i "${SSH_KEY}")
fi
SSH_TARGET="${SSH_USER}@${SERVER_IP}"

echo "==> 1/4 构建前端"
cd "${PROJECT_ROOT}/web"
[ -d node_modules ] || npm install
npm run build

echo "==> 2/4 同步 OpenAPI 文档站副本"
cp "${PROJECT_ROOT}/api/openapi.yaml" "${PROJECT_ROOT}/internal/docssite/assets/openapi.yaml"

echo "==> 3/4 交叉编译 Linux/${ARCH}（纯 Go 无 CGO，静态）"
cd "${PROJECT_ROOT}"
GOOS=linux GOARCH="${ARCH}" CGO_ENABLED=0 \
  go build -trimpath -ldflags="-s -w" -o litmus-linux ./cmd/server

echo "==> 4/4 上传并重启服务"
ssh "${SSH_OPTS[@]}" "${SSH_TARGET}" "sudo mkdir -p '${REMOTE_DIR}' && sudo chown \$(id -u):\$(id -g) '${REMOTE_DIR}'"
scp "${SCP_OPTS[@]}" "${PROJECT_ROOT}/litmus-linux" "${SSH_TARGET}:${REMOTE_DIR}/litmus.new"
# 首次部署时若远程无 config.yaml，则放一份生产模板（不覆盖已有配置）
scp "${SCP_OPTS[@]}" "${PROJECT_ROOT}/deploy/config.production.yaml" "${SSH_TARGET}:${REMOTE_DIR}/config.yaml.example"

ssh "${SSH_OPTS[@]}" "${SSH_TARGET}" bash -s <<EOF
set -euo pipefail
cd '${REMOTE_DIR}'
[ -f config.yaml ] || cp config.yaml.example config.yaml
# 配置文件须归 litmus 所有且 600，否则以服务用户读取会 permission denied
[ -f config.yaml ] && sudo chown litmus:litmus config.yaml && sudo chmod 600 config.yaml
mv litmus.new litmus
chmod +x litmus
sudo systemctl daemon-reload
sudo systemctl restart '${SERVICE_NAME}'
sleep 2
if sudo systemctl is-active '${SERVICE_NAME}'; then
  echo "SERVICE_ACTIVE"
else
  echo "SERVICE_NOT_ACTIVE —— 最近日志："
  sudo journalctl -u '${SERVICE_NAME}' -n 40 --no-pager
fi
EOF

rm -f "${PROJECT_ROOT}/litmus-linux"
echo "==> 完成。日志：ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
