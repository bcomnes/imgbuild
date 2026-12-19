# Reproducible builder for imgbuild embedded Linux microVM assets (vmlinuz + initramfs.cpio.gz)
# and compressed static QEMU binaries.
#
# Usage (from repo root):
#   docker build --platform linux/arm64 --output type=local,dest=pkg/vmassets/assets/arm64 -f vm/Dockerfile --target vm-bundle .
#   docker build --platform linux/amd64 --output type=local,dest=pkg/vmassets/assets/amd64 -f vm/Dockerfile --target vm-bundle .
#   docker build --platform linux/amd64 --output type=local,dest=pkg/qemuassets/assets/linux-amd64 -f vm/Dockerfile --target qemu-bundle .
#   docker build --platform linux/arm64 --output type=local,dest=pkg/qemuassets/assets/linux-arm64 -f vm/Dockerfile --target qemu-bundle .

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS imgbuild-guest
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
COPY *.go ./
COPY pkg ./pkg
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/imgbuild .

# Fetch guaranteed statically-linked qemu-user binaries for cross-architecture emulation.
FROM ubuntu:24.04 AS qemu-binaries
ARG TARGETARCH
RUN apt-get update -qq && \
    apt-get install -qqy --no-install-recommends qemu-user-static && \
    mkdir -p /qemu && \
    if [ "$TARGETARCH" = "arm64" ]; then \
        cp /usr/bin/qemu-x86_64-static /qemu/qemu-x86_64-static; \
        cp /usr/bin/qemu-arm-static /qemu/qemu-arm-static; \
    else \
        cp /usr/bin/qemu-aarch64-static /qemu/qemu-aarch64-static; \
        cp /usr/bin/qemu-arm-static /qemu/qemu-arm-static; \
    fi

FROM alpine:3.21 AS rootfs
ARG TARGETARCH

# Install Alpine linux-virt kernel and disk/chroot tooling.
RUN apk add --no-cache \
    busybox-static \
    ca-certificates \
    dosfstools \
    e2fsprogs \
    e2fsprogs-extra \
    gptfdisk \
    iproute2-minimal \
    kmod \
    linux-virt \
    parted \
    psmisc \
    util-linux-misc \
    xz \
    zstd

COPY --from=qemu-binaries /qemu/* /usr/bin/

# Assemble kernel (vmlinuz) and self-contained initramfs.cpio.gz.
RUN mkdir -p /out/vm /out/qemu /initrd/bin /initrd/sbin /initrd/usr/bin /initrd/usr/sbin /initrd/usr/local/bin /initrd/etc /initrd/proc /initrd/sys /initrd/dev /initrd/tmp /initrd/run /initrd/mnt/host /initrd/lib/modules

# Apple Virtualization.framework on arm64 expects an uncompressed Linux Image.
RUN cp /boot/vmlinuz-virt /out/vm/vmlinuz && \
    MAGIC="$(od -An -tx1 -N2 /out/vm/vmlinuz | tr -d ' \n')" && \
    if [ "$TARGETARCH" = "arm64" ] && [ "$MAGIC" = "1f8b" ]; then \
        mv /out/vm/vmlinuz /out/vm/vmlinuz.gz && gunzip /out/vm/vmlinuz.gz; \
    fi

COPY --from=imgbuild-guest /out/imgbuild /initrd/usr/local/bin/imgbuild
COPY vm/init /initrd/init
RUN chmod +x /initrd/init /initrd/usr/local/bin/imgbuild

# Populate initrd with busybox, kernel modules, disk tools, shared libraries, and static QEMU binaries.
RUN cp /bin/busybox.static /initrd/bin/busybox && \
    chroot /initrd /bin/busybox --install -s /bin && \
    cp -a /lib/modules/* /initrd/lib/modules/ && \
    for bin in /sbin/modprobe /sbin/parted /usr/sbin/parted /usr/sbin/partprobe /usr/bin/sgdisk /sbin/e2fsck /sbin/resize2fs /usr/bin/fuser /sbin/ip /usr/bin/xz /usr/bin/zstd /usr/bin/qemu-x86_64-static /usr/bin/qemu-aarch64-static /usr/bin/qemu-arm-static; do \
        if [ -x "$bin" ]; then \
            mkdir -p "/initrd$(dirname "$bin")"; \
            cp -L "$bin" "/initrd$bin"; \
            ldd "$bin" 2>/dev/null | awk '/=>/ {print $3} /^\// {print $1}' | while read -r lib; do \
                if [ -f "$lib" ]; then \
                    mkdir -p "/initrd$(dirname "$lib")"; \
                    cp -Ln "$lib" "/initrd$lib"; \
                fi; \
            done; \
        fi; \
    done && \
    for q in /usr/bin/qemu-*-static; do \
        if [ -x "$q" ]; then \
            gzip -9 -c "$q" > "/out/qemu/$(basename "$q").gz"; \
        fi; \
    done && \
    cp -a /etc/ssl /initrd/etc/ssl || true && \
    mkdir -p /initrd/usr/share/udhcpc && \
    printf '#!/bin/sh\ncase "$1" in\n  bound|renew)\n    ip addr flush dev "$interface"\n    ip addr add "$ip/$mask" dev "$interface"\n    [ -n "$router" ] && ip route replace default via "$router" dev "$interface"\n    : > /etc/resolv.conf\n    for d in $dns; do echo "nameserver $d" >> /etc/resolv.conf; done\n    ;;\nesac\n' > /initrd/usr/share/udhcpc/default.script && \
    chmod +x /initrd/usr/share/udhcpc/default.script && \
    (cd /initrd && find . -print0 | cpio --null -ov --format=newc | gzip -9 > /out/vm/initramfs.cpio.gz)

FROM scratch AS vm-bundle
COPY --from=rootfs /out/vm/vmlinuz /vmlinuz
COPY --from=rootfs /out/vm/initramfs.cpio.gz /initramfs.cpio.gz

FROM scratch AS qemu-bundle
COPY --from=rootfs /out/qemu/ /
