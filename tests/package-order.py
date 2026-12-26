"""Exercise the two-pass package guard with offline deterministic builders."""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile
import unittest


class PackageOrder(unittest.TestCase):
    def run_checks(self, fault="", args=(), inherited="0"):
        with tempfile.TemporaryDirectory() as home:
            root = Path(home)
            for name in ("package", "tools", "tests", "dist"):
                (root / name).mkdir()
            shutil.copyfile(Path(__file__).with_name("package.sh"), root / "tests/package.sh")
            (root / "package/VERSION").write_text("1.2.3-r4")
            (root / "tests/package-fetch.py").write_text("")
            (root / "tests/package-order.py").write_text("")
            (root / "tools/build.sh").write_text('echo "$ARCH" > built\n')
            (root / "tools/package.sh").write_text(r"""
set -eu
if [ "$(cat built)" != "$ARCH" ]; then
    echo "-$ARCH" >>calls
    case "$FAULT:$ARCH" in
        accepted:x86_64) exit 0 ;;
        crash:*) exit 77 ;;
        unrelated:*) echo 'missing image' >&2; exit 1 ;;
    esac
    test "${PACKAGE_TEST:-0}" = 0 || exit 2
    echo "Run ARCH=$ARCH sh tools/build.sh before packaging this target." >&2
    exit 1
fi
echo "+$ARCH" >>calls
if test "${PACKAGE_TEST:-0}" = 0; then
    test "$FAULT" != stale || exit 0
    test "$FAULT" != broken || exit 39
fi
out="${PACKAGE_TEST_OUT:-dist}"
echo apk >"$out/luci-app-wrtflow-$VERSION.$ARCH.apk"
echo ipk >"$out/luci-app-wrtflow_${VERSION}_$ARCH.ipk"
if test "$FAULT" = changed && test "${PACKAGE_TEST:-0}" = 0; then
    echo changed >>"$out/luci-app-wrtflow_${VERSION}_$ARCH.ipk"
fi
""")
            env = dict(os.environ, FAULT=fault, PACKAGE_TEST=inherited)
            proc = subprocess.run(["sh", "tests/package.sh", *args], cwd=root, env=env,
                                  capture_output=True, timeout=15)
            log = root / "calls"
            return proc.returncode, log.read_text().splitlines() if log.exists() else []

    def test_order(self):
        arm = ["+aarch64_generic", "+aarch64_generic", "-x86_64"]
        x64 = ["+x86_64", "+x86_64", "-aarch64_generic"]
        self.assertEqual(self.run_checks(), (0, arm + x64))
        self.assertEqual(self.run_checks(args=["aarch64_generic"]), (0, arm))
        self.assertEqual(self.run_checks(args=["x86_64"], inherited="1"), (0, x64))

    def test_rejections(self):
        for fault in ("accepted", "crash", "unrelated", "stale", "changed", "broken"):
            with self.subTest(fault=fault):
                self.assertNotEqual(self.run_checks(fault)[0], 0)
        for args in ([""], ["amd64"], ["x86_64", "aarch64_generic"]):
            self.assertEqual(self.run_checks(args=args), (2, []))


if __name__ == "__main__":
    unittest.main()
