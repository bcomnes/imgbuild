#!/usr/bin/env bash
# Runs arm64 unit tests, verifies embedded asset generation and build, and checks the
# missing-/dev/kvm preflight diagnostic when the runner does not expose /dev/kvm.
set -euo pipefail

make test
go generate -tags embedassets ./...
CGO_ENABLED=0 go build -tags embedassets -o ./imgbuild .
trap 'rm -f ./imgbuild' EXIT
./imgbuild version

if [ ! -e /dev/kvm ]; then
	echo "Runner lacks /dev/kvm as expected on GitHub-hosted ARM64; verifying preflight diagnostic"
	tmpdir="$(mktemp -d)"
	trap 'rm -rf "$tmpdir" ./imgbuild' EXIT
	tmpcfg="$tmpdir/imgbuild.json"
	cat > "$tmpcfg" <<'EOF'
{"source":{"urls":["missing.img"],"checksum_type":"none"},"image":{"path":"out.img","partitions":[{"index":1,"mountpoint":"/"}]}}
EOF
	if ./imgbuild build -backend=vm "$tmpcfg" >"$tmpdir/out.log" 2>&1; then
		echo "expected -backend=vm to fail when /dev/kvm is absent" >&2
		exit 1
	fi
	grep -q "/dev/kvm" "$tmpdir/out.log"
fi
