# Litmus 部署指南（单台境外服务器 · 境内外均可访问 · 免备案）

本方案用**一台腾讯云轻量香港服务器**长期运行：境内境外都能访问、免 ICP 备案、
海外 AI（OpenAI/Anthropic/Figma）与 GitLab 直连。架构：

```
浏览器 ─HTTPS→ Caddy(443, 自动证书) ─→ Litmus(127.0.0.1:8080, 内嵌前端+文档站)
                                          ├─ SQLite: /var/lib/litmus/litmus.db
                                          └─ systemd 守护，开机自启
```

## 文件清单

| 文件 | 用途 |
|---|---|
| `deploy.sh` | 本机交叉编译 Linux 二进制 → 上传 → 远程重启 |
| `deploy.env.example` | 服务器连接配置模板（复制为 `deploy.env` 填写） |
| `config.production.yaml` | 生产配置模板（部署为 `/opt/litmus/config.yaml`） |
| `litmus.service` | systemd 单元（守护 + 加固 + 首启管理员） |
| `Caddyfile` | 反向代理 + 自动 HTTPS |
| `backup.sh` | SQLite 在线一致性备份（保留最近 14 份，可选传 COS） |

## 一、购买服务器

- 机型：**腾讯云轻量应用服务器**，地域 **香港**（免备案）
- 配置：**2核2G / 50G SSD / Ubuntu 24.04**（1核2G 也能跑，编译期建议 2G）
- 若实测国内晚高峰访问卡，再升级到**内地优化(CN2)线路**，无需改架构

## 二、服务器初始化（一次性）

```bash
# 安全组：仅放通 22(建议限自己 IP)、80、443
sudo apt-get update && sudo apt-get install -y sqlite3 curl

# 安装 Caddy（官方源）
sudo apt-get install -y debian-keyring debian-archive-keyring apt-transport-https
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' | sudo tee /etc/apt/sources.list.d/caddy-stable.list
sudo apt-get update && sudo apt-get install -y caddy

# 专用用户与目录
sudo useradd --system --home /var/lib/litmus --shell /usr/sbin/nologin litmus || true
sudo mkdir -p /opt/litmus /var/lib/litmus /var/backups/litmus
sudo chown -R litmus:litmus /var/lib/litmus /var/backups/litmus
```

## 三、放置配置与服务

```bash
# 1) 生产配置（先在本机改好 encryption_key 与各项，再上传）
openssl rand -base64 32        # 生成密钥，填入 config.production.yaml 的 encryption_key
sudo cp config.production.yaml /opt/litmus/config.yaml
sudo chown litmus:litmus /opt/litmus/config.yaml && sudo chmod 600 /opt/litmus/config.yaml

# 2) systemd 单元（先把 LITMUS_ADMIN_PASSWORD 换成强密码）
sudo cp litmus.service /etc/systemd/system/litmus.service
sudo systemctl daemon-reload && sudo systemctl enable litmus

# 3) Caddy（把 litmus.example.com 换成你的域名）
sudo cp Caddyfile /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

## 四、域名解析

腾讯云 DNSPod 控制台给域名加一条 **A 记录**：子域名（如 `litmus`）→ 服务器公网 IP。
境外服务器**无需备案**，解析生效且 Caddy 拿到证书后即可用 HTTPS 访问。

## 五、部署 / 更新

```bash
cp deploy/deploy.env.example deploy/deploy.env   # 填 SERVER_IP 等
bash deploy/deploy.sh                            # 编译→上传→重启
```

## 六、验证

1. 打开 `https://litmus.你的域名`，用 admin 登录（密码在 systemd 单元里预设）
2. **立即在个人设置改密**
3. 「系统设置 → AI 模型」登记真实模型（境内服务器需确认 Base URL 可 `curl` 通）
4. 「系统设置 → 系统集成」按需配飞书 / GitLab / Figma（保存即热重建，无需重启）
5. 用 mock 或真实模型跑一次生成冒烟

## 七、备份

```bash
sudo cp backup.sh /opt/litmus/backup.sh && sudo chmod +x /opt/litmus/backup.sh
sudo crontab -e
# 30 3 * * * /opt/litmus/backup.sh >> /var/log/litmus-backup.log 2>&1
```

**离线安全备份 `encryption_key`**：丢失则库中所有加密敏感值无法解密。

## 八、后续可选

- **迁境内（如确有需要）**：新机器装好环境后，拷贝 `/opt/litmus/litmus` 二进制 +
  `/var/lib/litmus/litmus.db`（用 backup.sh 产物恢复），改 DNS 指过去即可。境内需先完成 ICP 备案。
- **切 PostgreSQL**：改 `config.yaml` 的 `database.type: postgres` + `postgres_dsn`，重启自动迁移。
- **异地容灾**：在 backup.sh 里启用 COS 上传。

## 安全要点

- Litmus 只监听 `127.0.0.1:8080`，对外仅 Caddy 暴露 443
- 密钥/Token 一律后台配置，AES-256-GCM 落库、接口脱敏、留空保留原值
- SSH 用密钥登录、禁用 root 密码登录；安全组最小化放通
