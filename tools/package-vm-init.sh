#!/bin/sh
[ -n "${WRTFLOW_VM:-}" ] && [ -f /.wrtflow-guest ] &&
  [ "$(cat /.wrtflow-guest)" = "apk-$WRTFLOW_VM" ] || exit 1
[ "$$" = 1 ] || exit 1
set -e
trap 'poweroff -f' EXIT
mount -t devtmpfs devtmpfs /dev
mount -t proc proc /proc
mount -t sysfs sysfs /sys
insmod /usr/lib/modules/*/kernel/drivers/block/virtio_blk.ko
export SOURCE_DATE_EPOCH="$(cat epoch)"
apk --version
sh make.sh stage result.apk "$(cat name)" "$(cat version)" "$(cat arch)" "$(cat deps)"
if [ -f test.sh ]; then sh test.sh; fi
dd if=result.apk of=/dev/vda bs=512 seek=1
echo "$(stat -c %s result.apk) $(sha256sum result.apk | cut -d' ' -f1)" | dd of=/dev/vda
sync
