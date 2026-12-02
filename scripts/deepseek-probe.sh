#!/bin/sh
# Out-of-band probe for the "tunnel up, opencode dies" failure.
#
# The session being tested is the one that reports the result, so it cannot be
# the observer. Run this in a background shell, then bring the tunnel up. It
# waits for the tunnel itself, measures DeepSeek, and writes to a file that
# survives the session freezing.
#
#   sh scripts/deepseek-probe.sh > /tmp/deepseek-probe.txt 2>&1 &
#   sudo ~/.vpn-over-https/vpn-up.sh
#
# Then, from another terminal or after recovery:
#
#   cat /tmp/deepseek-probe.txt
set -u

OUT=/tmp/deepseek-probe.txt
exec >>"$OUT" 2>&1

log() { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*"; }
sep() { printf '%s\n' "------------------------------------------------------------"; }

log "probe started; waiting for the tunnel"

# Wait up to 5 minutes for the tunnel interface to appear.
i=0
while [ $i -lt 300 ]; do
  if ifconfig 2>/dev/null | grep -q "inet 10\.66\.0\.2"; then break; fi
  sleep 1
  i=$((i+1))
done

if ! ifconfig 2>/dev/null | grep -q "inet 10\.66\.0\.2"; then
  log "tunnel never appeared; nothing to measure"
  exit 1
fi

log "tunnel is up"
sep

# 1. What did macOS put in the resolver?
log "resolvers:"
scutil --dns 2>/dev/null | sed -n 's/.*nameserver\[[0-9]*\] : /  /p' | sort -u | head -4
sep

# 2. Name resolution three different ways. Node uses getaddrinfo, which is the
#    one that matters for opencode.
log "dig api.deepseek.com:"
dig +short +time=3 +tries=1 api.deepseek.com A 2>&1 | head -3

log "dscacheutil:"
dscacheutil -q host -a name api.deepseek.com 2>&1 | head -3

log "getaddrinfo (what Node calls):"
python3 - <<'PY'
import socket, time
t = time.time()
try:
    print(" ", socket.getaddrinfo("api.deepseek.com", 443)[0][4], f"{time.time()-t:.3f}s")
except Exception as e:
    print("  FAILED:", e, f"{time.time()-t:.3f}s")
PY
sep

# 3. Can we actually talk to it?
log "curl https://api.deepseek.com/ (401 means reachable and refusing auth):"
curl -4 -sS -o /dev/null \
  -w "  status=%{http_code} dns=%{time_namelookup}s connect=%{time_connect}s tls=%{time_appconnect}s total=%{time_total}s\n" \
  --max-time 20 https://api.deepseek.com/ 2>&1 | head -2

log "curl a range of body sizes, to expose an MTU or streaming stall:"
for n in 1000 4000 16000 64000; do
  curl -4 -sS -o /dev/null --max-time 20 \
    -w "  ${n}B: status=%{http_code} total=%{time_total}s\n" \
    "https://api.deepseek.com/?probe=$n" 2>&1 | head -1
done
sep

# 4. Is it DeepSeek specifically, or all TLS through the tunnel?
log "control: api.anthropic.com and api.ipify.org"
curl -4 -sS -o /dev/null -w "  anthropic status=%{http_code} total=%{time_total}s\n" --max-time 20 https://api.anthropic.com/v1/models 2>&1 | head -1
curl -4 -sS -w "  ipify -> %{http_code} " --max-time 20 https://api.ipify.org 2>&1 | head -1
sep

log "route to DeepSeek's address:"
IP=$(dig +short +time=3 api.deepseek.com A | head -1)
[ -n "$IP" ] && /sbin/route -n get "$IP" 2>&1 | awk '/gateway|interface/ {print "  "$0}'
sep

log "probe finished"
