#!/usr/bin/env bash
# 服务器一次性初始化：以 root（或 sudo）在服务器上执行。
# 用法（本机）：
#   scp deploy/{server-init.sh,config.production.yaml,litmus.service,Caddyfile} ubuntu@IP:/tmp/
#   ssh ubuntu@IP 'sudo DOMAIN=kaitechen.com bash /tmp/server-init.sh'
# 幂等：可重复执行。加密密钥仅在 config.yaml 不存在时生成，避免覆盖导致密文失效。
set -euo pipefail

DOMAIN="${DOMAIN:?请用 DOMAIN=your.domain 指定域名}"
export DEBIAN_FRONTEND=noninteractive

echo "==> 安装依赖（sqlite3 / caddy）"
apt-get update -y
apt-get install -y sqlite3 curl debian-keyring debian-archive-keyring apt-transport-https gnupg
if ! command -v caddy >/dev/null 2>&1; then
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' > /etc/apt/sources.list.d/caddy-stable.list
  apt-get update -y
  apt-get install -y caddy
fi

echo "==> 创建 litmus 用户与目录"
id litmus >/dev/null 2>&1 || useradd --system --home /var/lib/litmus --shell /usr/sbin/nologin litmus
mkdir -p /opt/litmus /var/lib/litmus /var/backups/litmus /var/log/caddy
chown -R litmus:litmus /var/lib/litmus /var/backups/litmus

echo "==> 生成生产配置 /opt/litmus/config.yaml"
if [ ! -f /opt/litmus/config.yaml ]; then
  ENC_KEY="$(openssl rand -base64 32)"
  cp /tmp/config.production.yaml /opt/litmus/config.yaml
  sed -i "s|encryption_key: \".*\"|encryption_key: \"${ENC_KEY}\"|" /opt/litmus/config.yaml
  # 把密钥存一份到仅 root 可读的位置，便于离线备份
  echo "${ENC_KEY}" > /root/litmus-encryption-key.txt
  chmod 600 /root/litmus-encryption-key.txt
  echo "    加密密钥已生成并备份到 /root/litmus-encryption-key.txt（请离线保存）"
fi
chown litmus:litmus /opt/litmus/config.yaml
chmod 600 /opt/litmus/config.yaml

echo "==> 安装 systemd 单元"
cp /tmp/litmus.service /etc/systemd/system/litmus.service

echo "==> 配置 Caddy（域名 ${DOMAIN} 与 litmus.${DOMAIN}）"
sed "s|__DOMAIN__|${DOMAIN}|g" /tmp/Caddyfile > /etc/caddy/Caddyfile

systemctl daemon-reload
systemctl enable litmus
systemctl reload caddy || systemctl restart caddy

echo "==> 初始化完成（litmus 二进制由 deploy.sh 上传后启动）"
