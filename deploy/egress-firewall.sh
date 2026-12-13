#!/bin/sh
set -eu

EGRESS_PROXY_IP="${EGRESS_PROXY_IP:-172.30.0.2}"
INTERNAL_PROXY_IP="${INTERNAL_PROXY_IP:-172.31.0.2}"
INTERNAL_APP_IP="${INTERNAL_APP_IP:-172.31.0.3}"
PUBLISH_PROXY_IP="${PUBLISH_PROXY_IP:-172.29.0.2}"
PUBLISH_FRONTEND_IP="${PUBLISH_FRONTEND_IP:-172.31.0.4}"

if ! command -v iptables >/dev/null 2>&1; then
    printf '%s\n' "iptables is required" >&2
    exit 1
fi

if ! iptables -S DOCKER-USER >/dev/null 2>&1; then
    printf '%s\n' "Docker must be running with the iptables firewall backend" >&2
    exit 1
fi

if [ ! -e /proc/sys/net/bridge/bridge-nf-call-iptables ]; then
    if ! modprobe br_netfilter; then
        printf '%s\n' "br_netfilter is required for bridge traffic filtering" >&2
        exit 1
    fi
fi

if [ ! -e /proc/sys/net/bridge/bridge-nf-call-iptables ]; then
    printf '%s\n' "bridge netfilter sysctl is unavailable" >&2
    exit 1
fi

printf '1\n' > /proc/sys/net/bridge/bridge-nf-call-iptables

add_rule() {
    command_name="$1"
    chain="$2"
    shift 2
    if ! "$command_name" -C "$chain" "$@" >/dev/null 2>&1; then
        "$command_name" -I "$chain" 1 "$@"
    fi
}

for subnet in \
    0.0.0.0/8 \
    10.0.0.0/8 \
    100.64.0.0/10 \
    127.0.0.0/8 \
    168.63.129.16/32 \
    169.254.0.0/16 \
    172.16.0.0/12 \
    192.0.0.0/24 \
    192.0.2.0/24 \
    192.88.99.0/24 \
    192.168.0.0/16 \
    198.18.0.0/15 \
    198.51.100.0/24 \
    203.0.113.0/24 \
    224.0.0.0/4 \
    240.0.0.0/4
do
    add_rule iptables DOCKER-USER -s "$EGRESS_PROXY_IP" -d "$subnet" -j DROP
done

add_rule iptables DOCKER-USER -s "$INTERNAL_PROXY_IP" -d "$INTERNAL_APP_IP" -p tcp --dport 8080 -m conntrack --ctstate NEW -j DROP
add_rule iptables INPUT -s "$INTERNAL_APP_IP" -j DROP
add_rule iptables INPUT -s "$INTERNAL_PROXY_IP" -j DROP
add_rule iptables INPUT -s "$EGRESS_PROXY_IP" -j DROP
add_rule iptables DOCKER-USER -s "$PUBLISH_PROXY_IP" -j DROP
add_rule iptables DOCKER-USER -s "$PUBLISH_PROXY_IP" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
add_rule iptables DOCKER-USER -s "$PUBLISH_PROXY_IP" -d "$PUBLISH_FRONTEND_IP" -p tcp --dport 8080 -m conntrack --ctstate NEW -j ACCEPT

printf '%s\n' "SimpleLoader network restrictions installed"
