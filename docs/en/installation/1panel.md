# Quick Deployment Guide for 1Panel

This guide explains how to deploy **XboardRelayPlus** (`relaypanel`) using 1Panel.

**Go 1.24 or later** is required when building from source, with **no PHP, MySQL, or Redis required**. Docker deployments bundle `relaypanel` together with both `linux/amd64` and `linux/arm64` relay agent binaries inside the container, so host Go is not required.

## 1. Environment Preparation

Install 1Panel:

```bash
curl -sSL https://resource.fit2cloud.com/1panel/package/quick_start.sh -o quick_start.sh && \
sudo bash quick_start.sh
```

## 2. Environment Configuration

Install from 1Panel App Store:
- **OpenResty** (any recent version; enable external HTTP/HTTPS port access for reverse proxy & TLS)

> No MySQL, PostgreSQL, or Redis instance is needed. `XboardRelayPlus` stores inventory and SSH management keys in `./relay-data/` (`inventory.json` and `management.key`).

## 3. Deployment Steps

1. Add a Reverse Proxy Website in 1Panel:
   - Go to **Website** > **Create Website** > **Reverse Proxy**
   - Domain: enter your panel domain (e.g. `relay.example.com`)
   - Code: `xboardrelayplus`
   - Proxy address: `127.0.0.1:8787` (or `http://xboardrelayplus:8787` if OpenResty shares `1panel-network` in bridge mode)
   - Enable **HTTPS** (Let's Encrypt SSL certificate) — `relaypanel` uses HTTP Basic Auth (`Authorization` header), so always access it over HTTPS or an SSH tunnel.

2. Configure the Reverse Proxy Nginx location block with a `120s` timeout (SSH server installation and multi-hop probe calls can take longer than standard 60s web requests):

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

> If your OpenResty container runs strictly inside Docker without host networking, change `proxy_pass http://127.0.0.1:8787;` to `proxy_pass http://xboardrelayplus:8787;`.

3. Clone the repository and prepare configuration directories:

```bash
cd /opt/1panel/apps/openresty/openresty/www/sites/xboardrelayplus/index

git clone --depth 1 https://github.com/Sakawat-hossain/xboardrelayplus.git ./
cp compose.1panel.sample.yaml compose.yaml
cp .env.example .env
mkdir -p relay-data && chmod 700 relay-data
```

`compose.yaml` and `.env` are gitignored so local changes survive `git pull`. See [docker-compose.md](./docker-compose.md) for other Compose templates.

4. Set a strong admin password (at least **12 characters**; avoid bare `$` characters in `.env`) inside `.env`:

```bash
PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
sed -i "s/^RELAY_ADMIN_PASSWORD=.*/RELAY_ADMIN_PASSWORD=${PASS}/" .env
echo "Saved RELAY_ADMIN_PASSWORD in .env (username: admin)"
```

5. Start the panel container:

```bash
docker compose up -d
```

> If GHCR image pulls are unavailable in your region or you prefer building from source, uncomment `build: .` in `compose.yaml` and run `docker compose up -d --build`.

6. Sign in & operate:
   - Open `https://your-domain` in your browser.
   - Sign in with username **`admin`** and your `RELAY_ADMIN_PASSWORD`.

## 4. Version Updates & Backups

Update with prebuilt image:

```bash
cd /opt/1panel/apps/openresty/openresty/www/sites/xboardrelayplus/index
git pull origin main
docker compose pull && docker compose up -d
```

Or rebuild from local source (`build: .` enabled in `compose.yaml`):

```bash
git pull origin main
docker compose up -d --build
```

> **Back up `relay-data/` regularly** — it holds `inventory.json` (your server and route definitions) and `management.key` (the Ed25519 SSH key authorized on your remote relay servers).
