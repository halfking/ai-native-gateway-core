#!/usr/bin/env bash
set -euo pipefail

# Reversible L0 isolation guard for the 211 host.
# This script deliberately changes only a campaign-owned chain and its three
# jump points. It never flushes or replaces an existing host or Docker chain.

CHAIN="${GW_LOAD_FIREWALL_CHAIN:-GWLOAD_L0_20261221}"
COMMENT="${GW_LOAD_FIREWALL_COMMENT:-GWLOAD-L0-20261221}"
CLIENT_IP="${GW_LOAD_CLIENT_IP:-192.168.31.32}"
GATEWAY_IP="${GW_LOAD_GATEWAY_IP:-192.168.31.211}"
MOCK_IP="${GW_LOAD_MOCK_IP:-192.168.31.30}"
IPTABLES="${IPTABLES_BIN:-iptables}"

require_root() {
  if [[ "$(id -u)" != 0 ]]; then
    echo "firewall-allowlist.sh requires root" >&2
    exit 77
  fi
}

chain_exists() {
  "${IPTABLES}" -S "${CHAIN}" >/dev/null 2>&1
}

add_rule() {
  "${IPTABLES}" -A "${CHAIN}" "$@"
}

add_jump() {
  local parent="$1"
  "${IPTABLES}" -I "${parent}" 1 -m comment --comment "${COMMENT}" -j "${CHAIN}"
}

apply_rules() {
  if chain_exists; then
    echo "${CHAIN} already exists; refusing to mutate it" >&2
    "${IPTABLES}" -S "${CHAIN}" >&2
    exit 2
  fi

  "${IPTABLES}" -N "${CHAIN}"

  # Match the original published destination. Docker DNAT happens before
  # DOCKER-USER, so matching only the post-DNAT container port 8781 would also
  # block the future campaign gateway published on 18881.
  for port in 443 8781 8783 8784; do
    add_rule -s "${CLIENT_IP}" -p tcp -m tcp \
      -m conntrack --ctorigdst "${GATEWAY_IP}" --ctorigdstport "${port}" \
      -m comment --comment "${COMMENT}" -j REJECT --reject-with tcp-reset
  done

  # When 18881 is live, only the designated client may reach it. The client
  # rule above remains a default RETURN, so this is an allowlist gate.
  add_rule ! -s "${CLIENT_IP}" -p tcp -m tcp \
    -m conntrack --ctorigdst "${GATEWAY_IP}" --ctorigdstport 18881 \
    -m comment --comment "${COMMENT}" -j REJECT --reject-with tcp-reset

  # The test egress proxy uses only 19080-19091. Block the known existing
  # provider/mock ports on both host-originated and container-forwarded paths.
  for port in 8086 8090 8899; do
    add_rule -d "${MOCK_IP}" -p tcp -m tcp --dport "${port}" \
      -m comment --comment "${COMMENT}" -j REJECT --reject-with tcp-reset
  done
  add_rule -j RETURN

  add_jump INPUT
  add_jump OUTPUT
  add_jump DOCKER-USER
  echo "applied ${CHAIN}"
  "${IPTABLES}" -S INPUT
  "${IPTABLES}" -S OUTPUT
  "${IPTABLES}" -S DOCKER-USER
  "${IPTABLES}" -S "${CHAIN}"
}

delete_jump() {
  local parent="$1"
  while "${IPTABLES}" -D "${parent}" -m comment --comment "${COMMENT}" -j "${CHAIN}" >/dev/null 2>&1; do
    :
  done
}

rollback_rules() {
  if ! chain_exists; then
    echo "${CHAIN} is absent"
    exit 0
  fi

  delete_jump INPUT
  delete_jump OUTPUT
  delete_jump DOCKER-USER
  "${IPTABLES}" -F "${CHAIN}"
  "${IPTABLES}" -X "${CHAIN}"
  echo "rolled back ${CHAIN}"
}

status_rules() {
  if ! chain_exists; then
    echo "${CHAIN} is absent"
    exit 1
  fi
  "${IPTABLES}" -S INPUT
  "${IPTABLES}" -S OUTPUT
  "${IPTABLES}" -S DOCKER-USER
  "${IPTABLES}" -S "${CHAIN}"
}

reconcile_rules() {
  if ! chain_exists; then
    echo "${CHAIN} is absent; run apply first" >&2
    exit 2
  fi
  if ! "${IPTABLES}" -S "${CHAIN}" | grep -F -- "--comment ${COMMENT}" >/dev/null; then
    echo "${CHAIN} exists without the campaign comment; refusing to mutate it" >&2
    exit 2
  fi

  # Add only missing rules to the campaign-owned chain. This preserves the
  # existing chain and avoids a gap in the deny path during a rule revision.
  for port in 8086 8090 8899; do
    if ! "${IPTABLES}" -C "${CHAIN}" -d "${MOCK_IP}" -p tcp -m tcp --dport "${port}" \
      -m comment --comment "${COMMENT}" -j REJECT --reject-with tcp-reset >/dev/null 2>&1; then
      "${IPTABLES}" -I "${CHAIN}" 1 -d "${MOCK_IP}" -p tcp -m tcp --dport "${port}" \
        -m comment --comment "${COMMENT}" -j REJECT --reject-with tcp-reset
    fi
  done
  echo "reconciled ${CHAIN}"
  "${IPTABLES}" -S "${CHAIN}"
}

require_root
case "${1:-}" in
  apply) apply_rules ;;
  rollback) rollback_rules ;;
  status) status_rules ;;
  reconcile) reconcile_rules ;;
  *) echo "usage: $0 {apply|rollback|status|reconcile}" >&2; exit 64 ;;
esac
