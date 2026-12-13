# XboardRelayPlus — Project Design v1.2

Status: both route modes confirmed by owner; implementation specification, not implemented software.
Date: 2026-11-05
Owner ecosystem: XboardPlus panel + XboardRelayPlus agent + XboardNodePlus exit.

## 1. Product goal

Manage entry servers and forwarding paths to existing SG VPN nodes from XboardPlus. Offer users a reachable entry endpoint and choose stable paths using measurements. Lower latency and better throughput are goals to verify on the actual network, not guaranteed by adding a relay. Real IPLC/IEPL connectivity is supplied by a network provider; this software manages endpoints that can use public or private links.

Supported mode A (main/default): User → China entry → HK relay → SG XboardNodePlus → Internet.
Supported mode B (operator-selectable): User → China entry → SG XboardNodePlus → Internet.

Keep both modes available in the project. The operator chooses the active mode per listener/route set and may publish separate entry ports for both modes at the same time. HK is the initial default, not a mandatory hop for direct mode. Switching mode affects new connections; established streams remain pinned until completion or failure. Cross-mode automatic fallback is OFF by default and must be explicitly enabled with an allowed fallback path. If no authorized healthy path remains, reject new connections and report the path unavailable.

## 2. Architecture

```mermaid
flowchart LR
    P[XboardPlus panel] -. desired configuration / ACK / metrics .-> E[China entry agent]
    P -. desired configuration / ACK / metrics .-> H[HK transit agent]
    P -. existing node API .-> S[SG XboardNodePlus]
    U[User VPN client] --> E
    E -->|Main/default: via HK| H
    E -->|Optional direct mode| S
    H --> S
    S --> I[Internet]
```

Dashed links are the control plane over authenticated HTTPS. Solid links carry user traffic. The panel never forwards VPN payloads. Panel downtime must not interrupt established forwarding under the last successfully applied configuration.

| Component | Responsibility |
|---|---|
| XboardPlus | Enrollment, authorized targets, relay listeners, route sets, subscriptions, config revisions, health, audit |
| XboardRelayPlus entry | Public TCP listener, approved destination selection, connection pinning, local health checks, operational metrics |
| XboardRelayPlus transit | Forward entry traffic to approved SG destinations; restrict accepted sources where possible |
| XboardNodePlus exit | Existing VMess/VLESS authentication, quotas, user traffic reports, outbound Internet access |
| VPN client | Connect to published entry address; retain SG protocol identity and security settings |

## 3. Scope and delivery boundaries

MVP: Linux agent, TCP forwarding, one entry and one logical exit per listener, both direct and HK-transit modes, panel APIs, versioned configuration, health reports, subscription integration and rollback. Default route is explicit and manually selected.

Second milestone: multiple approved direct or HK relay paths to the SAME logical SG exit, automatic selection for NEW connections, hysteresis and draining. Do not switch an established TCP stream between paths.

Later: native UDP forwarding with bounded source sessions, idle expiry and destination pinning; redundant entry endpoints; operator-managed encrypted inter-relay links; optional provider/private-line inventory. Do not advertise Hysteria2/TUIC support before UDP acceptance passes. VMess/VLESS UDP carried inside a supported TCP transport is different from native UDP forwarding.

No arbitrary SOCKS/open-proxy service, shell execution API, remote executable download, or automatic firewall changes in the initial agent. No new end-user UI work in this design phase.

## 4. End-to-end connection behavior

1. Admin registers the existing SG node as an authorized exit target.
2. Admin enrolls an entry agent and, for HK mode, an HK transit agent.
3. Admin creates a listener, selects direct or HK mode, and chooses approved paths to that exit. Separate listeners can publish both modes simultaneously.
4. Panel validates the complete graph, reserves ports and produces immutable per-agent revisions.
5. In HK mode, downstream transit configuration is applied and checked before enabling the entry listener. Direct mode checks the SG destination before enabling the listener.
6. Subscription generation advertises the entry host/port, preserving the logical SG node identity.
7. Client bytes pass through relays unchanged. SG authenticates the user and enforces the plan.
8. SG reports billable user usage once. Relay byte counters remain operational metrics.

TLS SNI, certificate validation name, WebSocket Host/path, gRPC service name, UUID, encryption and REALITY public key/short ID remain bound to the exit configuration. Only the connection address and port are overridden unless an explicit tested transport adapter says otherwise. Rewriting all host-related fields to the entry address would break some transports.

TCP forwarding normally hides the original client source IP from the exit. UUID-based accounting remains possible, but source-IP/device-limit behavior must be tested and documented. Do not inject PROXY protocol unless that exact exit inbound supports and explicitly enables it. The MVP cannot promise original-client-IP-based device enforcement.

## 5. Main entities and constraints

Use dedicated relay tables. Existing `ServerRoute` maps to `v2_server_route`; do not silently reuse it for relay topology. Existing `Server` remains the logical VPN exit and `ServerMachine` remains node inventory.

| Entity | Essential fields / constraints |
|---|---|
| relay_agents | id, name, region, roles, public_address, enabled, identity_fingerprint, capabilities, last_seen_at, desired_revision, applied_revision |
| relay_exit_targets | id, server_id, destination_address, destination_port, transport, approved_by; must reference an existing authorized exit |
| relay_listeners | id, entry_agent_id, bind_address, port, transport, route_set_id, enabled; unique per agent/address/port/transport; reject wildcard conflicts |
| relay_route_sets | id, exit_target_id, route_mode (direct/via_hk), selection_mode, preferred_path_id, allow_cross_mode_fallback (default false), policy; every member targets the SAME logical exit |
| relay_paths | id, route_set_id, name, priority, enabled; ordered hop records, one forwarding agent for direct mode, two for HK mode; SG is the exit, not another relay |
| relay_path_hops | path_id, position, agent_id, upstream_listener_id; mode-specific ordered roles: China entry for direct, China entry → HK transit for via_hk; no repeated agent, loop, or panel/metadata/control destination |
| relay_publications | logical server_id, listener_id, advertised_host, advertised_port, client capability filter, display name |
| relay_config_revisions | agent_id, monotonic revision, digest, immutable config, author, created_at; unique agent/revision |
| relay_config_acks | agent_id, revision, applied_digest, status, error_code, timestamp; distinguish received/prepared/applied/rejected |
| relay_metric_samples | agent/path identifiers, metric names, interval, sequence, process_epoch, timestamps; bounded retention |
| relay_audit_events | actor, action, object, revision, redacted change, outcome, request_id |

Secrets are not stored in config history or audit records. Foreign keys and explicit deletion rules prevent removing an exit still used by an enabled route. Addresses must be authorized both centrally and by an agent-local policy, including revalidation after DNS resolution.

## 6. Admin workflow and future screens

Navigation proposal: Infrastructure → Relay Agents / Listeners / Routes / Health / Deployment History.

Agent enrollment → select SG exit → choose direct/HK mode → add path hops → reserve entry port → validate → prepare/apply downstream → probe → enable entry → publish subscription.

A route detail screen should show ordered hops, selected path, applied revisions, end-to-end probe status, per-link RTT/loss, connection count, bytes/sec and recent failovers. Never present entry ICMP latency as user-to-SG latency. Throughput numbers must be measured and labeled with timestamp, endpoints and test conditions.

A preview must show the entry address that subscribers receive and the preserved exit TLS/protocol identity. Maintenance mode drains old connections while refusing or rerouting new ones; force-close is a separate explicit operation.

## 7. Proposed API contract

New namespace; these endpoints do not currently exist.

| API | Behavior |
|---|---|
| POST /api/v2/admin/relay/enrollment-tokens | Short-lived, single-use agent enrollment token, role and allowed machine binding |
| POST /api/v2/relay/enroll | Redeem token over verified HTTPS; register agent public key; issue scoped identity |
| GET /api/v2/relay/config | Authenticated desired revision; ETag/304; agent receives only its own graph fragment |
| POST /api/v2/relay/config/ack | Idempotent revision/digest/status report; cannot ACK another agent's revision |
| POST /api/v2/relay/heartbeat | Agent status, capabilities, revision, boot/process epoch, bounded metrics |
| POST /api/v2/relay/probes | Directional/path measurements with sequence, duration and freshness |
| POST /api/v2/admin/relay/paths/validate | Validate topology, destinations, permissions, port conflicts and exit compatibility |
| POST /api/v2/admin/relay/deployments | Create revision set with optimistic version check and idempotency key |
| POST /api/v2/admin/relay/deployments/{id}/rollback | Publish a NEW revision with the previous known-good configuration |

Admin APIs use the existing authenticated admin middleware plus relay permissions. Agent identity uses scoped, revocable credentials; bootstrap token is discarded. Initial transport is HTTPS polling with jitter (e.g. 15 seconds), plus independent local failover. WebSocket notifications can be added later without making the data plane dependent on them.

## 8. Agent configuration example

Conceptual schema, not a runnable config yet. Documentation addresses only.

```yaml
schema_version: 1
agent_id: cn-entry-01
revision: 42
listeners:
  - id: sg-vless-entry
    bind: 0.0.0.0:24443
    transport: tcp
    route_set: sg-primary
route_sets:
  - id: sg-primary
    logical_exit_id: sg-node-01
    route_mode: via_hk
    selection: priority_failover
    allow_cross_mode_fallback: false
    paths:
      - id: via-hk
        priority: 10
        next_hop: 192.0.2.20:25443
limits:
  max_connections: 10000
  dial_timeout_seconds: 5
  idle_timeout_seconds: 300
```

Direct-mode alternative for the same route set (operator-selected, not automatically active alongside the example above):

```yaml
route_mode: direct
selection: priority_failover
allow_cross_mode_fallback: false
paths:
  - id: direct-sg
    priority: 10
    next_hop: 198.51.100.30:443
```

For simultaneous use, create separate listeners (for example, entry port 24443 for HK mode and 24444 for direct mode), each with its own route set/publication and the same SG logical exit. Do not bind both listeners to the same address/port. Keep accounting at the single logical exit.

HK receives its own listener-to-SG fragment, not the entry fragment. For public inter-relay links, deployment must explicitly choose approved source restrictions and/or an authenticated encrypted link. Do not assume raw forwarding alone authenticates the previous relay. Bind addresses and port ranges must obey local policy.

## 9. Health, selection and failover

Agent liveness and path health are separate states. Heartbeats show whether the control channel works; local dial/application probes show whether forwarding works. A healthy process does not prove a usable SG path.

Initial tunable policy: probe every 5 seconds with jitter; mark down after 3 consecutive failures; require 5 successes before recovery; hold selection for at least 60 seconds after a switch. Start with priority + failure detection; add latency/loss-based preference only after useful measurement history exists. Exclude disabled, stale, saturated, capability-incompatible and undeployed paths before scoring.

Measure both China → SG and China → HK → SG paths to the same controlled SG probe endpoint, using each actual forwarding path. Only operator-approved paths for the selected mode, plus explicitly enabled cross-mode fallbacks, are eligible for traffic. Use user-vantage tests separately for user-to-entry access. Keep ICMP, TCP connect, application handshake, loss and throughput measurements distinct. Do not run expensive speed tests continuously.

When multiple approved paths are configured, NEW connections choose a healthy path once; existing TCP connections stay pinned. A broken path can require client reconnection. Native UDP, when implemented, pins each source flow for its lifetime; route failure may interrupt that flow. Existing sessions cannot be promised seamless migration.

## 10. Safe configuration and operations

Validation precedes mutation. Build a new in-memory config, validate authorized targets/limits, open new listeners, then atomically publish. Preserve current listeners on rejection; record a machine-readable reason. Acknowledge applied only after listeners are active and config is durable. At restart, load last known-good state; reject corrupt or incompatible state.

For HK paths deploy downstream-first; gate entry publication on downstream ACK and probe success. Direct paths require SG reachability and entry ACK. Validate all selectable fallback paths before allowing selection. There is no instantaneous multi-host atomic transaction: failures leave the current published route intact, and partial revisions are reconciled. Rollback is a new monotonic revision, not acceptance of stale signed data.

Agent runs as an unprivileged dedicated user where possible; use high ports by default. Protect local state permissions, cap buffers/connection counts, stream with backpressure, bound UDP maps, close idle connections and implement graceful shutdown. No payload capture; redact credentials, query tokens and subscriber data from logs. Restrict metrics/admin ports to loopback or an authenticated management network.

Protect control APIs with rate limits, nonce/replay policy where applicable, identity revocation and signed revision envelopes. Revalidate resolved target IPs against local allowlists to block DNS rebinding and access to cloud metadata or unrelated internal services. Private target ranges can be allowed explicitly for legitimate private circuits.

## 11. Traffic and billing rules

SG logical node reports per-user usage to the existing billing flow exactly once. Multiple relay publications for one SG node are presentation endpoints, not new independent billable nodes. Apply any plan/node traffic multiplier at the logical exit only.

Relay link totals measure physical operational usage, including protocol overhead; they will differ from user billing totals. Counter reports include process epoch and sequence to prevent duplicate aggregation and handle restart resets. Set metrics retention (initial proposal: raw 7 days, hourly rollups 90 days) and verify operational cost before increasing it.

## 12. Implementation layout

```text
xboardplus/
  app/Models/Relay*.php
  app/Services/Relay/{TopologyValidator,ConfigCompiler,DeploymentService,PublicationService}.php
  app/Http/Controllers/V2/{Admin/RelayController,Relay/AgentController}.php
  database/migrations/*_create_relay_*.php
  tests/Feature/Relay/
xboardrelayplus/
  cmd/xboardrelayplus/
  internal/{agent,control,config,forward,health,metrics,policy}/
  configs/agent.example.yaml
  deploy/systemd/
  docs/PROJECT_DESIGN.md
```

Use Go for the new agent to fit the existing node stack. Keep its forwarding engine independent of the Xray/sing-box authentication engines. Reuse existing node exit behavior through documented interfaces rather than copying subscriber secrets into every relay.

## 13. Milestones and acceptance gates

| Phase | Deliverable | Required acceptance |
|---|---|---|
| 0 | Finish known billing/date/queue fixes; confirm one SG test node and server inventory | Existing regressions pass; test credentials isolated |
| 1 | TCP agent with local config and resource limits | Bidirectional forwarding, half-close, idle timeout, malformed config, restart and graceful drain tests |
| 2 | Enrollment + panel topology/config APIs | Unauthorized enrollment/config rejected; loop and port-conflict tests; failed deployment preserves active config |
| 3 | Subscription integration | Entry host/port correct; exit SNI/UUID/REALITY retained; user auth/quota/expiry verified on SG |
| 4 | Both direct/HK modes + approved-path failover | Both modes work independently and on separate simultaneous listeners; no cross-mode fallback unless enabled; downstream-first HK deployment; failure/recovery without flapping; established-flow behavior documented |
| 5 | Linux integration and release package | Real panel/Redis/queue/node/relay pipeline; sustained traffic, restart, revoke and rollback scenarios |
| 6 | Native UDP and advanced route preference | Flow pinning, timeout, spoofing/resource bounds, UDP loss and compatibility tests |

Initial performance acceptance compares direct and HK modes against an agreed baseline with the same client, exit and time window. Test manual mode selection, simultaneous listeners, and explicitly enabled cross-mode fallback. Verify fallback remains disabled by default. Record RTT percentiles, jitter, packet loss, sustained upload/download, concurrent connection success, CPU and RAM. Agree target numbers from a baseline before claiming improvement. Test expected concurrency and link rate on the intended hardware; a sample config limit is not a capacity claim.

## 14. Decisions needed before live deployment

- Actual entry locations/ISPs, optional HK transit host for HK mode, and SG node details.
- Per-listener active mode, whether both are published simultaneously, and whether cross-mode fallback is explicitly enabled.
- Public Internet vs provider private link on each segment; permitted source/target addresses.
- VMess/VLESS transport and TLS/REALITY settings to preserve.
- Required bandwidth, expected concurrency, operating budget and measured baseline.
- Whether original-client-IP-based device limits are required.
- Whether alternate entry addresses in subscriptions are acceptable when an entry host fails.

Implementation can start with TCP-only local tests and panel APIs without these production credentials. Live routing and latency claims require actual hosts and measurements.
