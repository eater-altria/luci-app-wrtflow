#!/bin/sh
# Only extracted onto a disposable J04 data disk by router-pppoe.py.
set -eu
[ "$PWD" = /tmp ] && [ -s token ] && grep -qw "j04=$(cat token)" /proc/cmdline || exit 1
[ "$(uname -r)" = 6.12.103 ] || exit 1
case "$1" in
 router) [ "$(cat /sys/class/net/eth0/address)" = 02:04:00:00:01:01 ]
         [ "$(cat /sys/class/net/eth1/address)" = 02:04:00:00:02:01 ] ;;
 client) [ "$(cat /sys/class/net/eth0/address)" = 02:04:00:00:01:02 ] ;;
 upstream) [ "$(cat /sys/class/net/eth0/address)" = 02:04:00:00:02:02 ] ;;
 *) exit 1 ;;
esac
echo 1 >/proc/sys/kernel/printk
chmod +x peer wrtflow ac
for service in dnsmasq odhcpd firewall; do
 /etc/init.d/$service stop || true
done
cat >/etc/config/network <<'NET'
config interface 'loopback'
 option device 'lo'
 option proto 'static'
 option ipaddr '127.0.0.1/8'
NET
if [ "$1" != upstream ]; then
 addr=10.11.0.1
 [ "$1" = router ] || addr=10.11.0.2
 cat >>/etc/config/network <<NET
config interface 'lan'
 option device 'eth0'
 option proto 'static'
 option ipaddr '$addr/24'
NET
fi
if [ "$1" = router ]; then
 cat >>/etc/config/network <<'NET'
config interface 'wan'
 option device 'eth1'
 option proto 'pppoe'
 option ipv6 '0'
 option peerdns '0'
 option pppd_options 'noauth noipv6'
NET
fi
/etc/init.d/network restart
sleep 4
/etc/init.d/firewall stop || true
case "$1" in
 upstream)
  ip link set eth0 up
  ./ac </dev/null >ac.log 2>&1 &
  sleep 1
  grep -q 'J46 ready' ac.log || { cat ac.log; exit 1; }
  ;;
 client)
  ip route add default via 10.11.0.1
  ;;
 router)
  for i in $(seq 1 35); do
   ip -4 addr show dev pppoe-wan 2>/dev/null | grep -q 'inet 192.0.2.1 peer 192.0.2.2' && break
   sleep 1
  done
  ip -4 addr show dev pppoe-wan | grep 'inet 192.0.2.1 peer 192.0.2.2'
  # 6.12 prints the network-order session field as a native hex integer (46 on ARM64 LE).
  grep -i '^00002e00[[:space:]]\+02:04:00:00:02:02[[:space:]]\+eth1$' /proc/net/pppoe || { cat /proc/net/pppoe; exit 1; }
  echo 1 >/proc/sys/net/ipv4/ip_forward
  cat >/etc/config/firewall <<'FW'
config defaults
 option input 'ACCEPT'
 option output 'ACCEPT'
 option forward 'DROP'
 option flow_offloading '0'
 option flow_offloading_hw '0'
config zone
 option name 'lan'
 list network 'lan'
 option input 'ACCEPT'
 option output 'ACCEPT'
 option forward 'REJECT'
config zone
 option name 'wan'
 list network 'wan'
 option input 'ACCEPT'
 option output 'ACCEPT'
 option forward 'DROP'
 option masq '1'
config forwarding
 option src 'lan'
 option dest 'wan'
FW
  /etc/init.d/firewall restart
  mkdir -p /etc/wrtflow.d
  chmod 700 /etc/wrtflow.d
  echo '{"version":1,"data":{"wans":["wan"],"lans":["lan"]}}' >/etc/wrtflow.d/traffic.json
  chmod 600 /etc/wrtflow.d/traffic.json
  ./wrtflow serve </dev/null >daemon.log 2>&1 &
  ;;
esac
