#!/bin/sh
set -eu
root=$1
output=$2
tool=${APK_TOOL:-apk}
chown -R 0:0 "$root"
find "$root" -type d -exec chmod 755 {} +
find "$root" -type f -perm -100 -exec chmod 755 {} +
find "$root" -type f ! -perm -100 -exec chmod 644 {} +
find "$root" -exec touch -d "@$SOURCE_DATE_EPOCH" {} +
"$tool" mkpkg --no-xattrs --info name:"$3" --info version:"$4" --info arch:"$5" \
  --info description:"Home network observability for LuCI" \
  --info build-time:"$SOURCE_DATE_EPOCH" --info license:MIT --info depends:"$6" \
  --script post-install:package/scripts/post-install \
  --script pre-upgrade:package/scripts/pre-upgrade \
  --script post-upgrade:package/scripts/post-upgrade \
  --script pre-deinstall:package/scripts/pre-deinstall \
  --script post-deinstall:package/scripts/post-deinstall \
  --files "$root" --output "$output"
"$tool" --no-network --allow-untrusted verify "$output"
mkdir "$output.check"
"$tool" --no-network --allow-untrusted extract --destination "$output.check" "$output"
diff -r "$root" "$output.check"
