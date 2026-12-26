#!/bin/sh
[ -n "${WRTFLOW_VM:-}" ] && [ -f /.wrtflow-guest ] &&
  [ "$(cat /.wrtflow-guest)" = "apk-$WRTFLOW_VM" ] || exit 1
# Guest only. Use real apk transactions with a stub rc.common and dependency providers.
set -eu
grep -qw "WRTFLOW_VM=$WRTFLOW_VM" /proc/cmdline
test "$(cat /proc/1/comm)" = init
test -f /stage/etc/config/wrtflow
test -f /result.apk
arch=$(cat arch)
echo "$arch" >/etc/apk/arch
mv /lib/apk/db /lib/apk/original
: >/etc/apk/world
name=$(cat name)
cat >/etc/rc.common <<'RC'
#!/bin/sh
if [ "$1" = /etc/init.d/rpcd ] && [ "$2" = reload ]; then
  echo 'rpcd reload' >>/actions
  exit 0
fi
[ "$1" = /etc/init.d/wrtflow ] || exit 1
echo "$2" >>/actions
case "$2" in
  enable) touch /enabled ;;
  disable) rm -f /enabled ;;
  enabled) test -f /enabled ;;
  start) touch /running ;;
  stop) rm -f /running ;;
  *) exit 1 ;;
esac
RC
mkdir -p /etc/init.d
echo '#!/bin/sh /etc/rc.common' >/etc/init.d/rpcd
chmod 755 /etc/rc.common /etc/init.d/rpcd
/etc/init.d/rpcd reload
test ! -f /running
pkg() {
  apk --repositories-file /dev/null --force-non-repository --no-network --no-progress --allow-untrusted --arch "$arch" "$@"
}
mkdir empty
for dep in $(cat deps); do
  apk mkpkg -I name:"$dep" -I version:1-r0 -I arch:"$arch" -F empty -o "$dep.apk"
done
pkg add --initdb ./luci-*.apk ./ucode-*.apk ./nftables-json.apk ./kmod-nft-core.apk ./rpcd.apk
cp -r stage previous
echo '# previous' >>previous/etc/config/wrtflow
sh make.sh previous old.apk "$name" 1.1.0-r3 "$arch" "$(cat deps)"
pkg add ./old.apk
test -f /enabled
test -f /running
echo '# local' >>/etc/config/wrtflow
cp /etc/config/wrtflow /saved
pkg add ./result.apk
cmp /saved /etc/config/wrtflow
test -s /etc/config/wrtflow.apk-new
cmp stage/usr/sbin/wrtflow /usr/sbin/wrtflow
test -f /enabled
test -f /running
/etc/init.d/wrtflow stop
/etc/init.d/wrtflow disable
pkg add ./old.apk
cmp /saved /etc/config/wrtflow
test ! -f /enabled
test ! -f /running
pkg add ./result.apk
test ! -f /enabled
test ! -f /running
cmp /saved /etc/config/wrtflow
/etc/init.d/wrtflow enable
/etc/init.d/wrtflow start
pkg del "$name"
test ! -e /usr/sbin/wrtflow
test ! -f /enabled
test ! -f /running
cmp /saved /etc/config/wrtflow
cat /actions
mkdir /guest
tar xzf /openwrt.tgz -C /guest
cp /etc/rc.common /guest/etc/rc.common
cp /current.ipk /old.ipk /opkg-test.sh /arch /guest/
mkdir -p /guest/dev /guest/proc /guest/tmp /guest/var/lock
mount -o bind /dev /guest/dev
mount -o bind /proc /guest/proc
(cd /stage && find . -type f ! -path ./etc/config/wrtflow -exec sha256sum {} +) >/guest/checksums
echo "ipk-$WRTFLOW_VM" >/guest/.wrtflow-guest
chroot /guest /bin/sh /opkg-test.sh
