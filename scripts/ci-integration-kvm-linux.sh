#!/usr/bin/env bash
# Runs the unprivileged Linux KVM integration suite with no host QEMU installed,
# validating the embedded (-tags embedassets) binary, plain go test auto-cache,
# and standalone plain CLI execution outside the repo (exercising static os.Executable reuse).
set -euo pipefail

for bin in qemu-system-x86_64 qemu-system-aarch64; do
	if command -v "$bin" >/dev/null 2>&1; then
		echo "error: host $bin is installed on PATH; KVM test must verify zero host QEMU dependency" >&2
		exit 1
	fi
done

if [ ! -e /dev/kvm ]; then
	echo "error: /dev/kvm is not available on this runner" >&2
	exit 1
fi

# Add the non-root CI runner user to the kvm group and re-exec under sg kvm so /dev/kvm
# permissions persist across udev events after each VM closes /dev/kvm.
if [ "${IMGBUILD_IN_KVM_GROUP:-}" != "1" ] && { [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; }; then
	sudo usermod -aG kvm "$USER"
	exec env IMGBUILD_IN_KVM_GROUP=1 sg kvm -c "$0"
fi

# 1. Self-contained offline build via go generate + -tags embedassets.
go generate -tags embedassets ./...
CGO_ENABLED=0 go build -tags embedassets -o ./imgbuild-embedded .
ls -lh ./imgbuild-embedded ./pkg/vmassets/assets/amd64/ ./pkg/vmassets/assets/linux-amd64/

IMGBUILD_EXPECT_NO_HOST_QEMU=1 go test -v -tags "kvmintegration embedassets" -run TestLinuxKVMIntegration ./pkg

# 2. Plain go build (no pre-build step, Option 1 auto-cache on first run).
CGO_ENABLED=0 go build -o ./imgbuild-plain .
PLAIN_CACHE="$(mktemp -d)"
SMOKE_DIR="$(mktemp -d)"
trap 'rm -rf "$PLAIN_CACHE" "$SMOKE_DIR" ./imgbuild-embedded ./imgbuild-plain' EXIT
IMGBUILD_EXPECT_NO_HOST_QEMU=1 IMGBUILD_TEST_CACHE_DIR="$PLAIN_CACHE" go test -v -tags kvmintegration -run TestLinuxKVMIntegration ./pkg

# 3. Standalone plain CLI smoke test outside the repo and without go on PATH,
# proving static os.Executable() reuse builds the cached guest initramfs end-to-end.
cp ./imgbuild-plain "$SMOKE_DIR/imgbuild"
mkdir -p "$SMOKE_DIR/cache"
cp -a "$PLAIN_CACHE/apk-cache" "$SMOKE_DIR/cache/apk-cache"
python3 - "$SMOKE_DIR" <<'PY'
import glob, io, json, os, sys, tarfile, zlib

smoke_dir = sys.argv[1]
apks = glob.glob(os.path.join(smoke_dir, "cache", "apk-cache", "v*", "x86_64", "main", "busybox-static-*.apk"))
assert apks, "missing cached x86_64 busybox-static apk"
raw = open(apks[0], "rb").read()
pos, bb = 0, None
while pos < len(raw):
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    chunk = d.decompress(raw[pos:])
    pos += len(raw[pos:]) - len(d.unused_data)
    with tarfile.open(fileobj=io.BytesIO(chunk)) as tf:
        for m in tf.getmembers():
            if m.name.lstrip("./") == "bin/busybox.static":
                bb = tf.extractfile(m).read()
assert bb, "bin/busybox.static not found in apk"

with tarfile.open(os.path.join(smoke_dir, "rootfs.tar.gz"), "w:gz") as out:
    for dname in ["bin", "usr", "usr/bin", "etc", "tmp", "proc", "sys", "dev", "dev/pts"]:
        ti = tarfile.TarInfo(dname)
        ti.type = tarfile.DIRTYPE
        ti.mode = 0o755
        out.addfile(ti)
    ti = tarfile.TarInfo("bin/busybox")
    ti.size = len(bb)
    ti.mode = 0o755
    out.addfile(ti, io.BytesIO(bb))
    for link, target in [("bin/sh", "busybox"), ("usr/bin/env", "/bin/busybox")]:
        ti = tarfile.TarInfo(link)
        ti.type = tarfile.SYMTYPE
        ti.linkname = target
        out.addfile(ti)

with open(os.path.join(smoke_dir, "motd.txt"), "w") as f:
    f.write("standalone-plain-cli-ok\n")

cfg = {
    "source": {"urls": ["rootfs.tar.gz"], "checksum_type": "none"},
    "image": {
        "method": "new",
        "path": "smoke.img",
        "size": "32M",
        "partition_table": "dos",
        "partitions": [{"index": 1, "start_sector": 2048, "size": "0", "type": "83", "filesystem": "ext4", "mountpoint": "/"}],
    },
    "provision": [
        {"type": "file", "source": "motd.txt", "destination": "/etc/motd", "mode": "0644"},
        {"type": "shell", "inline": ["test -f /etc/motd"]},
    ],
    "output": {"compress": "gz", "checksum": "sha256", "keep_raw": False},
}
with open(os.path.join(smoke_dir, "imgbuild.json"), "w") as f:
    json.dump(cfg, f, indent=2)
PY

(
	cd "$SMOKE_DIR"
	env PATH="/usr/bin:/bin" ./imgbuild build -backend=vm -cache-dir "$SMOKE_DIR/cache" "$SMOKE_DIR/imgbuild.json"
)
test -s "$SMOKE_DIR/smoke.img.gz"
test -s "$SMOKE_DIR/smoke.img.gz.sha256"
