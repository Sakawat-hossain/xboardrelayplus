# XboardRelayPlus

Standalone TCP relay management for Linux VPS hosts. The panel installs its relay binary over SSH, writes per-route systemd services, and gives the operator an entry IPv4 address and port. It runs independently of Xboard. No customer panel credentials are required.

## Open the panel

On Windows, double-click **Start-Panel.cmd** in this folder. Choose an admin password (at least 12 characters), leave the console open, and visit **http://127.0.0.1:8787**. Username: **admin**. The password applies to this panel process. Existing hosts and routes persist after restarting. index.html links to the management panel. preview.html opens the earlier sample design.

## Operate a route

1. Click **Add server**. Enter a name, public IPv4 address, SSH port, root password and ED25519 SSH host fingerprint from the VPS console (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`). The panel verifies that host key, uploads the matching Linux binary and authorizes its own management key. The bootstrap password is used in memory. Add Shanghai and, for transit routes, Hong Kong. Supported hosts run systemd on amd64 or arm64 Linux.
2. Choose **Create relay**. Select the incoming server and an unused port (1024–65535). For transit, select HK and its listener port. Enter the customer's actual VPN destination as IPv4:port. Save the route.
3. Click **Start**. For a transit route the panel checks HK → destination, starts HK, checks entry → HK, and starts the entry listener. The HK listener accepts connections from the registered entry IP. Direct routes go from entry to destination. Permit the intended inbound TCP ports in the VPS/network firewall. The entry host must use its registered IPv4 as its egress address to transit.
4. Copy **Xboard endpoint** to the client-facing host/port of the appropriate node in Xboard. Keep the exit protocol identity and TLS settings. **Test path** performs TCP connection checks on each hop and the entry listener. It does not authenticate a VPN user, test a customer's access network, or measure throughput.
5. **Stop** closes established connections. A stopped route can be edited or deleted. On partial deployment, retry Start or Stop to reconcile both hosts. The displayed route state records the last deployment result. Each running service restarts with systemd after a VPS reboot. Removing a server from inventory requires removing its routes first. To revoke SSH access fully, remove its panel key from /root/.ssh/authorized_keys on the host.

## Panel host

Keep a single panel process per data directory. The private management key and inventory are in relay-data. Restrict that directory to the service account and back it up. The panel listens only on loopback. For remote administration use an SSH local tunnel to that listener or an HTTPS reverse proxy. A server must allow initial SSH root password login or already authorize the panel key.

## Build

With Go 1.24 or later, build the panel for its host OS and build both Linux agents in bin. Execute from this directory. Linux shell example:

```sh
mkdir -p bin
go build -trimpath -o bin/relaypanel ./cmd/relaypanel
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/relay-linux-amd64 ./cmd/xboardrelayplus
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o bin/relay-linux-arm64 ./cmd/xboardrelayplus
read -rs -p 'Panel admin password: ' RELAY_ADMIN_PASSWORD
export RELAY_ADMIN_PASSWORD
./bin/relaypanel
```

The deployed services use standalone mode. Older polling-mode agents are a separate deployment option.

