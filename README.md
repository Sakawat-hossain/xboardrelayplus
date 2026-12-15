# XboardRelayPlus

<div align="center">

![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8.svg)
![Forwarding](https://img.shields.io/badge/Relay-TCP%20%2B%20Native%20UDP-blue.svg)
![PROXYv2](https://img.shields.io/badge/PROXY%20Protocol-v2%20(1--Hop%20%26%202--Hop)-green.svg)

</div>

## 📖 Introduction

**XboardRelayPlus** is a lightweight, unified Go relay daemon (`xboardrelayplus`) paired with a hardened SSH management web panel (`relaypanel`) and route benchmarking scripts (`tools/route-bench.{sh,cmd}`). It deploys single-hop or 2-hop (Entry → Transit → Exit) forwarding routes on Linux VPS hosts using `systemd`, preserving real customer IPs via **PROXY Protocol v2**.

---

## ✨ Features

- ⚡ **Zero-Copy TCP + Native UDP Relay:** Uses bare `*net.TCPConn` pipes for Linux kernel `splice(2)` zero-copy forwarding alongside an optional bounded NAT-session UDP relay (`-udp`, `-udp-timeout`, `-max-udp-sessions`).
- 🔗 **1-Hop & 2-Hop PROXY Protocol v2:** Supports `-proxy-protocol none|send|accept|both` (preserving `-proxy-protocol-v2` compatibility) so Entry → Transit → VPN Node chains carry the customer's real IP across multiple hops without modifying user accounts.
- 🌍 **DNS Target Resolver + SSRF Guard:** Supports both `IP:port` and `hostname:port` targets with cached TTL resolution (`-dns-ttl`), stale fallback on DNS errors, and SSRF filtering (`0.0.0.0/8`, link-local, multicast, private ranges unless `-allow-private-target` is set).
- 🛡️ **Production Daemon Resilience:** Exponential backoff on transient/`EMFILE` accept errors (instead of crashing the listener), safe `*net.TCPAddr` checks, and `SIGINT`/`SIGTERM` graceful connection draining (`-drain-timeout`, `TimeoutStopSec=20`, `LimitNOFILE=1048576`) plus idempotent BBR/sysctl TCP tuning on install.
- 🔒 **Hardened `relaypanel` UI:** Non-blocking `sync.RWMutex` + per-route `busy` state during slow SSH operations (`409 Conflict` on contention), inventory rollback on disk save failure, `shellQuote` & `validRouteID` command safety, Basic Auth brute-force rate limiting (`429`), and `Sec-Fetch-Site` + CSP/`Referrer-Policy` headers.
- 📊 **Hardened Route Bench Tools:** Includes [tools/route-bench.sh](./tools/route-bench.sh) and [tools/route-bench.cmd](./tools/route-bench.cmd) with strict host/port validation and injection-safe `/dev/tcp` probing.

---

## 🧩 XboardPlus Ecosystem

| Component | Repository | Role |
|---|---|---|
| **Control Panel** | [Sakawat-hossain/XboardPlus](https://github.com/Sakawat-hossain/XboardPlus) | Main billing, user portal, API, and WebSocket/REST node control |
| **VPN Node Agent** | [Sakawat-hossain/xboardnodeplus](https://github.com/Sakawat-hossain/xboardnodeplus) | `sing-box` + `xray-core` exit node with PROXY v2 bridge & trusted CIDR checks |
| **L4 Relay & Panel** | [Sakawat-hossain/xboardrelayplus](https://github.com/Sakawat-hossain/xboardrelayplus) | Dedicated Entry/Transit TCP+UDP forwarder, `relaypanel`, and `route-bench` |

---

## 🚀 Quick Start

### Deployment Guides

**Go 1.24 or later** is required for native/source builds (no PHP, MySQL, or Redis required). Docker deployments bundle `relaypanel` together with both `linux/amd64` and `linux/arm64` relay agent binaries inside the container.

- [Deploy with 1Panel](./docs/en/installation/1panel.md)
- [Deploy with Docker Compose](./docs/en/installation/docker-compose.md)
- [Deploy with aaPanel](./docs/en/installation/aapanel.md)
- [Deploy with aaPanel + Docker](./docs/en/installation/aapanel-docker.md) (Recommended)

### 1. Build Panel & Linux Agents

```bash
git clone https://github.com/Sakawat-hossain/xboardrelayplus.git && \
cd xboardrelayplus && \
mkdir -p bin && \
go build -trimpath -o bin/relaypanel ./cmd/relaypanel && \
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o bin/relay-linux-amd64 ./cmd/xboardrelayplus && \
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o bin/relay-linux-arm64 ./cmd/xboardrelayplus
```

### 2. Launch Management Panel

**On Linux:**
```bash
read -rs -p 'Panel admin password (12+ chars): ' RELAY_ADMIN_PASSWORD
export RELAY_ADMIN_PASSWORD
./bin/relaypanel
```

**On Windows:** Double-click `Start-Panel.cmd` (builds/expects `bin\relaypanel.exe`), enter an admin password (12+ characters), and visit **`http://127.0.0.1:8787`** (username: **`admin`**).

### 3. Operating a Route in `relaypanel`

1. **Add server:** Enter a display name, public IPv4 address, SSH port, one-time root password, and ED25519 host fingerprint (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`). `relaypanel` verifies the fingerprint, uploads the binary, applies BBR/sysctl tuning, and authorizes its management key.
2. **Create relay:** Pick an incoming server & port (`1024–65535`), optionally select a transit server/port, enter the VPN destination (`IP:port` or `host:port`), and toggle **UDP** and/or **PROXY Protocol v2** as needed.
3. **Start & Verify:** Click **Start** to probe upstream hops and enable hardened `systemd` units (`xboardrelayplus-<id>.service`). Copy the **Xboard client endpoint** into XboardPlus while keeping the exit node's TLS/protocol credentials unchanged.

### 4. Standalone Agent CLI Example

```bash
# Entry hop sending PROXY v2 to Transit; use -proxy-protocol both on Transit
./bin/relay-linux-amd64 -standalone \
  -listen 0.0.0.0:24443 \
  -target 198.51.100.20:25443 \
  -sources 0.0.0.0/0 \
  -proxy-protocol send \
  -udp
```

---

## 🧪 Verification & Route Benchmarking

```bash
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...

# Compare TCP handshake RTT / jitter / packet loss from a vantage box
bash ./tools/route-bench.sh --no-vantage --samples 40 203.0.113.10:24443 198.51.100.20:25443
```

---

## 📖 Documentation

- [Deploy with 1Panel](./docs/en/installation/1panel.md)
- [Deploy with Docker Compose](./docs/en/installation/docker-compose.md)
- [Deploy with aaPanel](./docs/en/installation/aapanel.md)
- [Deploy with aaPanel + Docker](./docs/en/installation/aapanel-docker.md) (Recommended)
- [Architecture & Design Notes](./docs/PROJECT_DESIGN.md)
- [Windows Bench Launcher](./tools/route-bench.cmd) & [Bench Script](./tools/route-bench.sh)
- [Web UI Prototype](./preview.html)

---

## 🔔 Important Notes

1. **Panel Security:** `relaypanel` binds exclusively to loopback (`127.0.0.1:8787`) by default. Docker bridge templates pass `-allow-non-loopback` inside the isolated container while mapping only host `127.0.0.1:8787:8787`. Administer remotely over an SSH tunnel or HTTPS reverse proxy, keep a single panel process per `relay-data/` directory, and back up `relay-data/` (contains `inventory.json` and `management.key`).
2. **Binary Management:** `bin/` and `relay-data/` are git-ignored so large compiled binaries and private SSH keys are never committed to Git.

---

## 📈 Star History

<a href="https://www.star-history.com/#Sakawat-hossain/xboardrelayplus&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/image?repos=Sakawat-hossain/xboardrelayplus&type=date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/image?repos=Sakawat-hossain/xboardrelayplus&type=date" />
   <img alt="Star History Chart" src="https://api.star-history.com/image?repos=Sakawat-hossain/xboardrelayplus&type=date" />
 </picture>
</a>
