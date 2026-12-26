#!/bin/sh
set -eu
[ "$PWD" = /tmp ] && [ -s token ] && grep -qw "j04=$(cat token)" /proc/cmdline || exit 1
[ "$(uname -r)" = 6.12.103 ] || exit 1
role=$1
echo 1 >/proc/sys/kernel/printk
chmod +x peer wrtflow
for service in dnsmasq odhcpd firewall; do
  /etc/init.d/$service stop || true
done
cat >/etc/config/network <<'NET'
config interface 'loopback'
 option device 'lo'
 option proto 'static'
 option ipaddr '127.0.0.1/8'
NET
link() {
  cat >>/etc/config/network <<NET
config interface '$1'
 option device '$2'
 option proto 'static'
 option ipaddr '$3/24'
 list ip6addr '$4/64'
NET
}
case "$role" in
 router)
  link lan eth0 10.11.0.1 fd11::1
  link guest eth1 10.22.0.1 fd22::1
  link wan eth2 192.0.2.1 fd33::1
  link wan2 eth3.44 198.51.100.1 fd44::1 ;;
 client) link lan eth0 10.11.0.2 fd11::2 ;;
 backend) link lan eth0 10.22.0.2 fd22::2 ;;
 upstream)
  link wan eth0 192.0.2.2 fd33::2
  link wan2 eth1.44 198.51.100.2 fd44::2 ;;
 *) exit 1 ;;
esac
/etc/init.d/network restart
sleep 4
/etc/init.d/firewall stop || true
serve() {
  ./peer serve "$1:9000" </dev/null >>peer.log 2>&1 &
}
case "$role" in
 router)
  echo 1 >/proc/sys/net/ipv4/ip_forward
  echo 1 >/proc/sys/net/ipv6/conf/all/forwarding
  cp firewall.j04 /etc/config/firewall
  /etc/init.d/firewall restart
  nft list table inet fw4 | grep j04-auto
  nft -f - <<'RULES'
table ip j04 {
 chain pre {
  type nat hook prerouting priority dstnat;
  iifname "eth0" ip daddr 192.0.2.1 tcp dport 19080 dnat to 10.22.0.2:9080
  ip daddr { 192.0.2.1, 198.51.100.1 } udp dport { 19000, 19001 } dnat to 10.22.0.2:9000
 }
 chain post {
  type nat hook postrouting priority srcnat;
  iifname "eth0" oifname "eth1" ct status dnat snat to 10.22.0.1
  oifname { "eth2", "eth3.44" } ip saddr 10.11.0.0/24 masquerade
 }
}
RULES
  mkdir -p /etc/wrtflow.d
  chmod 700 /etc/wrtflow.d
  cp traffic.json /etc/wrtflow.d/traffic.json
  chmod 600 /etc/wrtflow.d/traffic.json
  cat >/etc/wrtflow.d/alerts.json <<'JSON'
{"version":1,"data":{"rules":[{"id":"redial","name":"WAN redial","target":"wan","level":"warning","enabled":true,"count":1,"conditions":[{"metric":"quality.redials","threshold":1}]}]}}
JSON
  chmod 600 /etc/wrtflow.d/alerts.json
  ./wrtflow serve </dev/null >daemon.log 2>&1 &
  echo $! >daemon.pid ;;
 client)
  serve 10.11.0.2
  ip route add default via 10.11.0.1
  ip -6 route add default via fd11::1 ;;
 backend)
  ip route add default via 10.22.0.1
  ip -6 route add default via fd22::1
  ./peer listen 10.22.0.2:9080 </dev/null >>peer.log 2>&1 &
  serve 10.22.0.2
  serve '[fd22::2]' ;;
 upstream)
  ip -6 route add fd11::/64 via fd33::1
  serve 192.0.2.2
  serve 198.51.100.2
  serve '[fd44::2]'
  serve '[fd33::2]' ;;
esac
ip route
