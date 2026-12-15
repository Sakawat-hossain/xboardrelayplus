# XboardRelayPlus Deployment Guide for aaPanel Environment

## Table of Contents
1. [Requirements](#1-requirements)
2. [Quick Deployment](#2-quick-deployment)
3. [Reverse Proxy Configuration](#3-reverse-proxy-configuration)
4. [Process Management (Supervisor or systemd)](#4-process-management-supervisor-or-systemd)
5. [Maintenance & Upgrades](#5-maintenance--upgrades)

## 1. Requirements

### Hardware Requirements
- CPU: 1 core or above
- Memory: 512 MB or above
- Storage: 5 GB+ available disk space

### Software Requirements
- Operating System: Ubuntu 22.04+ / Debian 12+ (recommended)
- Latest aaPanel
- **Go 1.24 or later** (required to compile `relaypanel` and Linux `amd64`/`arm64` relay binaries)
- Nginx (for HTTPS termination and reverse proxy)
- Supervisor (or `systemd`)

> ⚠️ Unlike PHP-based panels, **XboardRelayPlus does not require PHP, MySQL, or Redis**. You can also deploy it cleanly alongside `XboardPlus` on the same host because `relaypanel` runs independently on `127.0.0.1:8787`.

## 2. Quick Deployment

### 2.1 Install aaPanel

```bash
URL=https://www.aapanel.com/script/install_6.0_en.sh && \
if [ -f /usr/bin/curl ]; then curl -ksSO "$URL"; else wget --no-check-certificate -O install_6.0_en.sh "$URL"; fi && \
bash install_6.0_en.sh aapanel
```

### 2.2 Install Nginx & Supervisor in aaPanel

In aaPanel App Store, install:
- **Nginx**
- **Supervisor** (optional if you prefer `systemd` below)

### 2.3 Install Go 1.24+

```bash
GO_VER=1.24.3
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) GOARCH=amd64 ;;
  aarch64|arm64) GOARCH=arm64 ;;
  *) echo "Unsupported arch: $ARCH"; exit 1 ;;
esac

curl -fsSL "https://go.dev/dl/go${GO_VER}.linux-${GOARCH}.tar.gz" -o /tmp/go.tgz && \
sudo rm -rf /usr/local/go && \
sudo tar -C /usr/local -xzf /tmp/go.tgz && \
rm -f /tmp/go.tgz && \
/usr/local/go/bin/go version
```

### 2.4 Create Website & Build XboardRelayPlus

1. Navigate to **aaPanel** > **Website** > **Add site**:
   - Domain: enter your panel domain (e.g. `relay.example.com`)
   - Database: **None**
   - PHP Version: **Pure Static**
2. Clone and build binaries:

```bash
cd /www/wwwroot/your-domain

chattr -i .user.ini 2>/dev/null || true
rm -rf .htaccess 404.html 502.html index.html .user.ini

git clone https://github.com/Sakawat-hossain/xboardrelayplus.git ./
bash install.sh
```

`install.sh` compiles `bin/relaypanel` plus both `bin/relay-linux-amd64` and `bin/relay-linux-arm64`, and prepares `relay-data/` with `chmod 700`.

## 3. Reverse Proxy Configuration

1. In aaPanel **Website** > Settings > **SSL**, issue a Let's Encrypt certificate and enable **Force HTTPS**.
2. In aaPanel **Website** > Settings > **Config** (or **Reverse Proxy**), forward requests to `127.0.0.1:8787`:

```nginx
location ^~ / {
    proxy_pass http://127.0.0.1:8787;
    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Authorization $http_authorization;
    proxy_pass_header Authorization;
    proxy_connect_timeout 15s;
    proxy_read_timeout 120s;
    proxy_send_timeout 120s;
    proxy_buffering off;
    proxy_cache off;
}
```

## 4. Process Management (Supervisor or systemd)

### Step 4.1 Create Protected Environment File

Generate a strong password (12+ characters) and store it with `0600` permissions:

```bash
sudo install -d -m 700 /etc/xboardrelayplus
PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
printf 'RELAY_ADMIN_PASSWORD=%s\n' "$PASS" | sudo tee /etc/xboardrelayplus/panel.env >/dev/null
sudo chmod 600 /etc/xboardrelayplus/panel.env
echo "Username: admin | Password saved in /etc/xboardrelayplus/panel.env"
```

### Option A: `systemd` Service (Recommended for Native Linux)

Create `/etc/systemd/system/xboardrelayplus-panel.service`:

```ini
[Unit]
Description=XboardRelayPlus Management Panel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=/www/wwwroot/your-domain
EnvironmentFile=/etc/xboardrelayplus/panel.env
ExecStart=/www/wwwroot/your-domain/bin/relaypanel -listen 127.0.0.1:8787 -data /www/wwwroot/your-domain/relay-data -bin /www/wwwroot/your-domain/bin
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
```

Enable and verify:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now xboardrelayplus-panel
sudo systemctl status xboardrelayplus-panel
curl -fsS http://127.0.0.1:8787/healthz
```

### Option B: aaPanel Supervisor

In aaPanel App Store > **Supervisor** > **Add Daemon**:
- **Name**: `xboardrelayplus`
- **Run User**: `root` (or the owner of `/www/wwwroot/your-domain` matching `relay-data/` ownership)
- **Run Directory**: `/www/wwwroot/your-domain`
- **Command**: `/bin/bash -c 'set -a && . /etc/xboardrelayplus/panel.env && set +a && exec /www/wwwroot/your-domain/bin/relaypanel -listen 127.0.0.1:8787 -data /www/wwwroot/your-domain/relay-data -bin /www/wwwroot/your-domain/bin'`

> Putting the password in `/etc/xboardrelayplus/panel.env` (`chmod 600`) keeps secrets out of Supervisor web UI fields and process lists.

## 5. Maintenance & Upgrades

```bash
cd /www/wwwroot/your-domain
bash update.sh
sudo systemctl restart xboardrelayplus-panel   # or restart in aaPanel Supervisor
```

> **Back up `/www/wwwroot/your-domain/relay-data/`** regularly (`inventory.json` and `management.key`).
