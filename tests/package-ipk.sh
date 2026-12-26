#!/bin/sh
[ -n "${WRTFLOW_VM:-}" ] && [ -f /.wrtflow-guest ] &&
  [ "$(cat /.wrtflow-guest)" = "ipk-$WRTFLOW_VM" ] || exit 1
set -eu
grep -qw "WRTFLOW_VM=$WRTFLOW_VM" /proc/cmdline
test -f /current.ipk
test -f /old.ipk
printf "arch all 1\narch noarch 5\narch x86_64 10\n" >>/etc/opkg.conf
if [ "$(cat /arch)" != x86_64 ]; then
  echo "arch $(cat /arch) 200" >>/etc/opkg.conf
fi
/etc/init.d/rpcd reload
test ! -f /running
opkg install /old.ipk
test -f /enabled
test -f /running
echo '# local' >>/etc/config/wrtflow
cp /etc/config/wrtflow /saved
opkg install /current.ipk
test -s /etc/config/wrtflow-opkg
test -x /usr/sbin/wrtflow
sha256sum -c /checksums
cmp /saved /etc/config/wrtflow
test -f /enabled
test -f /running
/etc/init.d/wrtflow stop
/etc/init.d/wrtflow disable
opkg --force-downgrade install /old.ipk
cmp /saved /etc/config/wrtflow
test ! -f /enabled
test ! -f /running
opkg install /current.ipk
test ! -f /enabled
test ! -f /running
cmp /saved /etc/config/wrtflow
/etc/init.d/wrtflow enable
/etc/init.d/wrtflow start
opkg remove luci-app-wrtflow
test ! -e /usr/sbin/wrtflow
test ! -f /enabled
test ! -f /running
cmp /saved /etc/config/wrtflow
cat /actions
