#!/usr/bin/env bash
# Litmus SQLite 备份：在线一致性备份（.backup 自动处理 WAL），保留最近 N 份
# 服务器需安装 sqlite3：sudo apt-get install -y sqlite3
# crontab 示例（每天 03:30，属主 litmus 或 root）：
#   30 3 * * * /opt/litmus/backup.sh >> /var/log/litmus-backup.log 2>&1
set -euo pipefail

DB_PATH="${DB_PATH:-/var/lib/litmus/litmus.db}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/litmus}"
KEEP="${KEEP:-14}"                       # 保留最近 14 份
TS="$(date +%Y%m%d-%H%M%S)"
TARGET="${BACKUP_DIR}/litmus-${TS}.db"

mkdir -p "${BACKUP_DIR}"

echo "[$(date)] 备份 ${DB_PATH} -> ${TARGET}"
sqlite3 "${DB_PATH}" ".backup '${TARGET}'"
gzip -f "${TARGET}"

# 清理过期备份
ls -1t "${BACKUP_DIR}"/litmus-*.db.gz 2>/dev/null | tail -n +$((KEEP + 1)) | xargs -r rm -f

# 可选：上传到腾讯云 COS 做异地冗余（先装 coscmd 并配置好密钥，取消下面注释）
# coscmd upload "${TARGET}.gz" "litmus-backup/$(basename "${TARGET}.gz")"

echo "[$(date)] 完成，当前保留 $(ls -1 "${BACKUP_DIR}"/litmus-*.db.gz 2>/dev/null | wc -l) 份"
