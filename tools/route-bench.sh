#!/usr/bin/env bash
# xboardrelayplus route-bench - compare two or more paths from THIS vantage point.
#
# Measures TCP handshake RTT, jitter and failure rate for each target, and
# prints the route if nexttrace, besttrace or mtr is available. Targets are sampled
# round-robin, not in blocks, so a passing congestion spike hits all of them
# equally instead of unfairly penalising whichever ran last.
#
#   ./route-bench.sh 38.76.171.41:36080 43.165.178.9:51443
#   ./route-bench.sh --samples 100 relay.example.com:36080 jp.example.com:51443

set -uo pipefail

SAMPLES="${SAMPLES:-40}"
DELAY="${DELAY:-0.2}"
TIMEOUT="${TIMEOUT:-5}"
TRACE="${TRACE:-1}"
EXPECT_CC="${EXPECT_CC:-CN}"
VANTAGE_CHECK=1

if [ -t 1 ]; then
  C_GRN=$'\033[32m'; C_YEL=$'\033[33m'; C_RED=$'\033[31m'
  C_DIM=$'\033[2m';  C_B=$'\033[1m';   C_0=$'\033[0m'
else
  C_GRN=; C_YEL=; C_RED=; C_DIM=; C_B=; C_0=
fi

usage() {
  cat >&2 <<EOF
usage: $0 [options] <host:port> [host:port ...]

  --samples N    handshakes per target (default $SAMPLES)
  --delay S      seconds between rounds (default $DELAY)
  --timeout S    per-handshake timeout (default $TIMEOUT)
  --expect CC    country this should run from (default $EXPECT_CC, "" to skip)
  --no-trace     skip the traceroute section
  --no-vantage   skip the "are you behind a VPN?" check

example:
  $0 --samples 100 38.76.171.41:36080 43.165.178.9:51443
EOF
  exit 1
}

TARGETS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --samples)    SAMPLES="${2:-}"; shift 2 ;;
    --delay)      DELAY="${2:-}"; shift 2 ;;
    --timeout)    TIMEOUT="${2:-}"; shift 2 ;;
    --expect)     EXPECT_CC="${2:-}"; shift 2 ;;
    --no-trace)   TRACE=0; shift ;;
    --no-vantage) VANTAGE_CHECK=0; shift ;;
    -h|--help)    usage ;;
    -*)           echo "error: unknown flag '$1'" >&2; usage ;;
    *)            TARGETS+=("$1"); shift ;;
  esac
done

[ "${#TARGETS[@]}" -ge 1 ] || usage
set -- "${TARGETS[@]}"

case "$SAMPLES" in ''|*[!0-9]*) echo "error: --samples must be a number" >&2; exit 1 ;; esac
[ "$SAMPLES" -ge 1 ] || { echo "error: --samples must be at least 1" >&2; exit 1; }
[[ "$DELAY" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { echo "error: --delay must be numeric" >&2; exit 1; }
[[ "$TIMEOUT" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { echo "error: --timeout must be numeric" >&2; exit 1; }

for t in "$@"; do
  case "$t" in
    *:*)
      port="${t##*:}"
      host="${t%:*}"
      host="${host#[}"
      host="${host%]}"
      case "$port" in
        ''|*[!0-9]*) echo "error: '$t' needs a numeric port" >&2; exit 1 ;;
      esac
      if [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
        echo "error: '$t' port out of range (1-65535)" >&2
        exit 1
      fi
      if [[ ! "$host" =~ ^[A-Za-z0-9._:][A-Za-z0-9._:-]*$ ]]; then
        echo "error: '$t' has an invalid host" >&2
        exit 1
      fi
      ;;
    *)
      echo "error: '$t' must be host:port" >&2
      exit 1
      ;;
  esac
  case "$(printf '%s' "$host" | tr '[:lower:]' '[:upper:]')" in
    ENTRY_IP|YOUR_IP|HOST|HOSTNAME|RELAY_IP|IP|X.X.X.X|*EXAMPLE.COM)
      echo "error: '$host' is a placeholder - put the real address there" >&2
      exit 1 ;;
  esac
done

now_ms() { date +%s%3N 2>/dev/null || echo $(( $(date +%s) * 1000 )); }

# One TCP handshake using positional arguments (never string-interpolated).
probe() {
  local host="$1" port="$2" s e
  host="${host#[}"
  host="${host%]}"
  s="$(now_ms)"
  if timeout "$TIMEOUT" bash -c 'exec 3<>"/dev/tcp/$1/$2"' _ "$host" "$port" 2>/dev/null; then
    e="$(now_ms)"
    echo $(( e - s ))
  fi
}

echo "${C_B}xboardrelayplus route-bench${C_0}  $SAMPLES samples/target, ${DELAY}s apart, round-robin"
echo "${C_DIM}vantage: $(hostname)  |  $(date '+%Y-%m-%d %H:%M:%S %Z')${C_0}"

if [ "$VANTAGE_CHECK" = 1 ] && [ -n "$EXPECT_CC" ] && command -v curl >/dev/null 2>&1; then
  cn_raw="$(curl -s --max-time 7 https://myip.ipip.net 2>/dev/null)" || cn_raw=""
  cn_ip="$(printf '%s' "$cn_raw" | grep -oE '([0-9]{1,3}\.){3}[0-9]{1,3}' | head -1)"

  fg_raw="$(curl -s --max-time 7 'http://ip-api.com/json/?fields=countryCode,country,city,isp,query' 2>/dev/null)" || fg_raw=""
  [ -z "$fg_raw" ] && fg_raw="$(curl -s --max-time 7 https://ipinfo.io/json 2>/dev/null)"
  fg_ip="$(printf '%s' "$fg_raw" | sed -n 's/.*"\(query\|ip\)":[ ]*"\([0-9.]*\)".*/\2/p' | head -1)"
  fg_cc="$(printf '%s' "$fg_raw" | sed -n 's/.*"country\(Code\)\?":[ ]*"\([A-Z][A-Z]\)".*/\2/p' | head -1)"
  fg_who="$(printf '%s' "$fg_raw" | tr -d '{}"' | tr ',' ' ' | tr -s ' ')"

  [ -n "$cn_ip" ] && echo "${C_DIM}egress (CN-routed) : $cn_ip${C_0}"
  [ -n "$fg_ip" ] && echo "${C_DIM}egress (foreign)   : $fg_who${C_0}"

  if [ -n "$cn_ip" ] && [ -n "$fg_ip" ] && [ "$cn_ip" != "$fg_ip" ]; then
    cat >&2 <<EOF
${C_RED}${C_B}STOP - split tunnelling detected.${C_0}
Chinese destinations leave from ${C_B}$cn_ip${C_0}, foreign ones from ${C_B}$fg_ip${C_0}.
Your proxy is in rule mode, so Chinese sites go DIRECT while everything else
is tunnelled. Add --no-vantage if you want to measure anyway.
EOF
    exit 2
  fi

  if [ -z "$fg_cc" ] && [ -z "$cn_ip" ]; then
    cat <<EOF
${C_YEL}egress: could not be determined${C_0} - lookup services timed out.
EOF
  elif [ -n "$fg_cc" ] && [ "$fg_cc" != "$EXPECT_CC" ]; then
    cat >&2 <<EOF
${C_RED}${C_B}STOP - this run will be meaningless.${C_0}
Your traffic is exiting in ${C_B}$fg_cc${C_0}, not ${C_B}$EXPECT_CC${C_0}.
Add --expect $fg_cc or --no-vantage to override.
EOF
    exit 2
  else
    echo "${C_GRN}vantage OK${C_0} - foreign traffic exits in ${fg_cc:-$EXPECT_CC}, no split tunnelling seen"
  fi
fi
echo

declare -A RESULTS LOSS
for t in "$@"; do RESULTS["$t"]=""; LOSS["$t"]=0; done

alive=(); dead=""
for t in "$@"; do
  host="${t%:*}"; port="${t##*:}"
  if [ -n "$(probe "$host" "$port")" ] || [ -n "$(probe "$host" "$port")" ]; then
    alive+=("$t")
  else
    dead="$dead $t"
  fi
done

if [ -n "$dead" ]; then
  cat >&2 <<EOF
${C_RED}unreachable:${C_0}${dead}
EOF
fi

if [ "${#alive[@]}" -eq 0 ]; then
  echo "${C_RED}every target is unreachable - nothing to measure.${C_0}" >&2
  exit 1
fi
if [ "${#alive[@]}" -lt $# ]; then
  echo "${C_YEL}continuing with ${#alive[@]} reachable target(s).${C_0}"
  echo
fi
set -- "${alive[@]}"
for t in "$@"; do RESULTS["$t"]=""; LOSS["$t"]=0; done

printf 'sampling'
for i in $(seq 1 "$SAMPLES"); do
  for t in "$@"; do
    host="${t%:*}"; port="${t##*:}"
    rtt="$(probe "$host" "$port")"
    if [ -n "$rtt" ]; then
      RESULTS["$t"]="${RESULTS[$t]} $rtt"
    else
      LOSS["$t"]=$(( LOSS[$t] + 1 ))
    fi
  done
  [ $(( i % 5 )) -eq 0 ] && printf '.'
  sleep "$DELAY"
done
echo " done"
echo

printf "%-28s %7s %7s %7s %7s %7s %8s\n" TARGET MIN AVG P90 MAX JITTER FAIL
printf "%-28s %7s %7s %7s %7s %7s %8s\n" "----------------------------" ------- ------- ------- ------- ------- --------

best_avg=""; best_target=""
for t in "$@"; do
  vals="${RESULTS[$t]}"
  lost="${LOSS[$t]}"
  if [ -z "$vals" ]; then
    printf "%-28s %7s %7s %7s %7s %7s %7d%%\n" "$t" - - - - - 100
    continue
  fi
  read -r mn avg p90 mx jit <<EOF
$(printf '%s\n' $vals | sort -n | awk '
  { v[NR]=$1; sum+=$1 }
  END {
    n=NR; mean=sum/n
    for (i=1;i<=n;i++) { d=v[i]-mean; ss+=d*d }
    p=int(n*0.9); if (p<1) p=1
    printf "%d %.1f %d %d %.1f", v[1], mean, v[p], v[n], sqrt(ss/n)
  }')
EOF
  total=$(( SAMPLES ))
  pct=$(( lost * 100 / total ))
  colour=""; [ "$pct" -gt 0 ] && colour="$C_YEL"; [ "$pct" -gt 5 ] && colour="$C_RED"
  printf "%-28s %7s %7s %7s %7s %7s %s%7d%%%s\n" "$t" "$mn" "$avg" "$p90" "$mx" "$jit" "$colour" "$pct" "$C_0"

  if [ -z "$best_avg" ] || awk "BEGIN{exit !($avg < $best_avg)}"; then
    best_avg="$avg"; best_target="$t"
  fi
done

echo
if [ -n "$best_target" ]; then
  echo "${C_GRN}fastest:${C_0} $best_target  (${best_avg} ms avg)"
fi

if [ "$TRACE" = 1 ]; then
  tracer=""
  for c in nexttrace besttrace mtr; do
    command -v "$c" >/dev/null 2>&1 && { tracer="$c"; break; }
  done
  if [ -n "$tracer" ]; then
    for t in "$@"; do
      host="${t%:*}"; port="${t##*:}"
      host="${host#[}"; host="${host%]}"
      echo "${C_B}== route to $host ($tracer) ==${C_0}"
      case "$tracer" in
        nexttrace) nexttrace -T -p "$port" "$host" 2>&1 | tail -25 ;;
        besttrace) besttrace -q 1 "$host" 2>&1 | tail -25 ;;
        mtr)       mtr -rwzc 20 "$host" 2>&1 | tail -25 ;;
      esac
      echo
    done
  fi
fi
