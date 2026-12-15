# XboardRelayPlus Deployment Guide for aaPanel + Docker (Recommended)

## Table of Contents
1. [Requirements](#1-requirements)
2. [Quick Deployment](#2-quick-deployment)
3. [Reverse Proxy Configuration](#3-reverse-proxy-configuration)
4. [Maintenance Guide](#4-maintenance-guide)
5. [Troubleshooting](#5-troubleshooting)

## 1. Requirements

### Hardware Requirements
- CPU: 1 core or above
- Memory: 512 MB or above
- Storage: 5 GB+ available space

### Software Requirements
- Operating System: Ubuntu 22.04+ / Debian 12+ (recommended)
- Latest version of aaPanel
- Docker and Docker Compose
- Nginx (for TLS termination and reverse proxy)

> **Go 1.24 or later** is required when building from source, with **no PHP, MySQL, or Redis required**. Docker deployments bundle `relaypanel` together with both `linux/amd64` and `linux/arm64` relay agent binaries inside the container, so host Go is not required.

## 2. Quick Deployment

### 2.1 Install aaPanel

```bash
URL=https://www.aapanel.com/script/install_6.0_en.sh && \
if [ -f /usr/bin/curl ]; then curl -ksSO "$URL"; else wget --no-check-certificate -O install_6.0_en.sh "$URL"; fi && \
bash install_6.0_en.sh aapanel
```

### 2.2 Install Docker

```bash
curl -sSL https://get.docker.com | bash
systemctl enable --now docker
```

### 2.3 Install Host Components in aaPanel

In aaPanel App Store, install:
- **Nginx** (for SSL + reverse proxy)
- ⚠️ Host Go, PHP, MySQL, and Redis are **not** required when running in Docker.

### 2.4 Create Website & Deploy XboardRelayPlus

1. Navigate to **aaPanel** > **Website** > **Add site**:
   - Domain: enter your panel domain (e.g. `relay.example.com`)
   - Database: **None**
   - PHP Version: select **Pure Static**
2. Deploy into the site directory:

```bash
cd /www/wwwroot/your-domain

chattr -i .user.ini 2>/dev/null || true
rm -rf .htaccess 404.html 502.html index.html .user.ini

git clone https://github.com/Sakawat-hossain/xboardrelayplus.git ./
cp compose.sample.yaml compose.yaml
cp .env.example .env
mkdir -p relay-data && chmod 700 relay-data
```

> `compose.sample.yaml` runs in bridge mode with `-allow-non-loopback` inside the container while binding **only `127.0.0.1:8787` on the host**. If you prefer `network_mode: host`, copy `compose.host.sample.yaml` instead (`cp compose.host.sample.yaml compose.yaml`).

3. Generate a strong admin password (at least **12 characters**; avoid bare `$` characters in `.env`):

```bash
PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
sed -i "s/^RELAY_ADMIN_PASSWORD=.*/RELAY_ADMIN_PASSWORD=${PASS}/" .env
echo "Username: admin | Password saved to .env"
```

4. Start services:

```bash
docker compose up -d
```

> If GHCR image pulls are unavailable in your region or you want to build directly from source, uncomment `build: .` in `compose.yaml` and run `docker compose up -d --build`.

5. Verify health:

```bash
docker compose ps
curl -fsS http://127.0.0.1:8787/healthz
```

Expected output: `ok`.

## 3. Reverse Proxy Configuration

1. In aaPanel Site Settings > **SSL**, enable HTTPS (Let's Encrypt) and **Force HTTPS** so Basic Auth credentials are always encrypted in transit.
2. In aaPanel Site Settings > **Config** (or **Reverse Proxy**), proxy requests to `127.0.0.1:8787`:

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

> **Running alongside XboardPlus:** `XboardRelayPlus` is a standalone control panel on port `8787` and will not conflict with `XboardPlus` on port `7001`. Add a separate website (e.g. `relay.example.com`) for `XboardRelayPlus`.

## 4. Maintenance Guide

### Upgrades

```bash
cd /www/wwwroot/your-domain
git pull origin main
docker compose pull && docker compose up -d
```

If building from local source (`build: .` enabled in `compose.yaml`):

```bash
git pull origin main
docker compose up -d --build
```

### Logs & Status

```bash
docker compose logs -f --tail=100
docker compose ps
```

### Backups

Back up `/www/wwwroot/your-domain/relay-data/` (`inventory.json` and `management.key`) and `.env` before server migrations.

## 5. Troubleshooting

- **Container exits with `set RELAY_ADMIN_PASSWORD to at least 12 characters`**: Edit `.env` and ensure `RELAY_ADMIN_PASSWORD` has at least 12 characters, then run `docker compose up -d`.
- **Port `8787` already in use**: Set `RELAY_LISTEN_PORT=8788` (or another unused port) in `.env`, run `docker compose up -d`, and update `proxy_pass http://127.0.0.1:8788;` in Nginx.
- **Browser rejects requests with `403 cross-site request rejected`**: Ensure you access the panel directly on its HTTPS origin and that `proxy_set_header Host $http_host;` is present in Nginx.
- **`504 Gateway Time-out` while installing a slow remote VPS**: Increase `proxy_read_timeout` and `proxy_send_timeout` to `120s` in Nginx.
