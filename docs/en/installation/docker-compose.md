# Quick Deployment Guide with Docker Compose

This guide explains how to deploy **XboardRelayPlus** (`relaypanel`) using Docker Compose.

**Go 1.24 or later** is required when building from source, with **no PHP, MySQL, or Redis required**. Docker deployments bundle `relaypanel` together with both `linux/amd64` and `linux/arm64` relay agent binaries inside `/app/bin/`.

## 1. Environment Preparation

Install Docker Engine & Compose plugin:

```bash
curl -sSL https://get.docker.com | bash
systemctl enable --now docker
```

## 2. Deployment Steps

1. Clone XboardRelayPlus and choose a Compose template:

```bash
git clone --depth 1 https://github.com/Sakawat-hossain/xboardrelayplus.git
cd xboardrelayplus
cp compose.sample.yaml compose.yaml
cp .env.example .env
mkdir -p relay-data && chmod 700 relay-data
```

> Available templates shipped in the repository:
>
> | File | Network | When to use |
> |---|---|---|
> | `compose.sample.yaml` | Bridge + `127.0.0.1:8787:8787` | Bare Docker, custom Nginx/Caddy, **aaPanel + Docker** (default) |
> | `compose.host.sample.yaml` | `network_mode: host` | Host-network setups sharing loopback directly |
> | `compose.1panel.sample.yaml` | Bridge + external `1panel-network` | 1Panel deployments sharing network with 1Panel OpenResty |
>
> `compose.yaml` and `.env` are gitignored so local edits survive `git pull`.
>
> Inside `compose.sample.yaml` and `compose.1panel.sample.yaml`, the container passes `-listen 0.0.0.0:8787 -allow-non-loopback` so Docker port publishing works inside the isolated bridge namespace while still binding **only `127.0.0.1:8787` on the host**.

2. Set a strong admin password (at least **12 characters**; avoid unescaped `$` characters in `.env`):

```bash
PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
sed -i "s/^RELAY_ADMIN_PASSWORD=.*/RELAY_ADMIN_PASSWORD=${PASS}/" .env
echo "Username: admin | Password saved to .env"
```

> If you want to change the host loopback port (for example to `8788`), set `RELAY_LISTEN_PORT=8788` in `.env`.

3. Start services:

```bash
docker compose up -d
```

> If GHCR image pulls are unavailable in your region or you want to build directly from source, uncomment `build: .` in `compose.yaml` and run `docker compose up -d --build`.

4. Verify container health:

```bash
docker compose ps
curl -fsS http://127.0.0.1:8787/healthz
```

Expected output: `ok`.

## 3. Safe Remote Access Options

Because `relaypanel` binds strictly to host loopback (`127.0.0.1:8787`), choose one of the two recommended access methods:

### Option A: HTTPS Reverse Proxy (Recommended for Team / Browser Access)

Terminate TLS with Nginx or Caddy in front of `127.0.0.1:8787`:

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

### Option B: SSH Local Port Tunnel (Zero Public Exposure)

Forward port `8787` from your local workstation over SSH:

```bash
ssh -L 8787:127.0.0.1:8787 -N user@your-panel-vps
```

Then open **`http://127.0.0.1:8787`** in your local browser and sign in as **`admin`**.

## 4. Updates, Rollback & Backups

Update with prebuilt image:

```bash
cd xboardrelayplus
git pull origin main
docker compose pull && docker compose up -d
```

Or rebuild from source:

```bash
cd xboardrelayplus
git pull origin main
docker compose up -d --build
```

To roll back, pin a specific SHA tag from `ghcr.io/sakawat-hossain/xboardrelayplus:<short-sha>` in `compose.yaml` and run `docker compose up -d`.

> **Back up `relay-data/` regularly** — it holds `inventory.json` and `management.key`.
