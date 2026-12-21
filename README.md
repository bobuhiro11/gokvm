# gokvm [![CI](https://github.com/bobuhiro11/gokvm/actions/workflows/ci.yml/badge.svg)](https://github.com/bobuhiro11/gokvm/actions/workflows/ci.yml) [![Coverage Status](https://coveralls.io/repos/github/bobuhiro11/gokvm/badge.svg?branch=main)](https://coveralls.io/github/bobuhiro11/gokvm?branch=main) [![code lines](https://sloc.xyz/github/bobuhiro11/gokvm?category=code)](https://sloc.xyz/github/bobuhiro11/gokvm?category=code) [![Go Reference](https://pkg.go.dev/badge/github.com/bobuhiro11/gokvm.svg)](https://pkg.go.dev/github.com/bobuhiro11/gokvm)


gokvm is a hypervisor that uses KVM as an acceleration.
It is implemented completely in the Go language.
With **only 1.5k lines of code**, it can **boot Linux 5.10**, the latest version at the time, without any modifications
(see [v0.0.1](https://github.com/bobuhiro11/gokvm/releases/tag/v0.0.1)).
It includes naive and simple device emulation for serial console, virtio-net, and virtio-blk.
The execution environment is limited to the x86-64 Linux environment.
This should be useful for those who are interested in how to use KVM from userland.
The latest version supports the following features:

- [x] KVM acceleration
- [x] Multiple virtual CPUs
- [x] Serial console
- [x] virtio-net
- [x] virtio-blk
- [x] Live migration over TCP with optional disk image transfer

**This is an experimental project, so please do not use it in production.**

![demo](https://raw.githubusercontent.com/bobuhiro11/gokvm/main/demo.gif)

## CLI

- **Host requirements:** x86-64 Linux with read and write access to `/dev/kvm`.
- **Download:** Extract the Linux amd64 archive from [GitHub Releases](https://github.com/bobuhiro11/gokvm/releases).
- **Build instead:** With Go 1.21 or newer, run `go build -o gokvm .` from the repository root.
- **Check KVM:** Run `./gokvm probe` to list KVM capabilities and supported CPUID entries.

### Boot a guest

1. Use an existing kernel and matching initrd, or prepare the example images with `make bzImage initrd` from the repository root.
2. Boot the guest:

   ```bash
   ./gokvm boot -k ./bzImage -i ./initrd
   ```

- **Boot options:** Run `./gokvm boot -h` for options such as vCPU count (`-c`), memory size (`-m`), TAP interface (`-t`), and disk image (`-d`).

### Boot an application from an OCI image

With Go installed, the setup target installs `crane` into `$(go env GOPATH)/bin`.
On Debian and Ubuntu, it uses APT if GNU `tar`, GNU `cpio`, or `gzip` is missing,
using `sudo` for non-root users. On other distributions, install those packages
with your package manager.

Use a trusted `linux/amd64` image with `/bin/sh` and basic utilities such as
`mount` and `poweroff` (for example, an Alpine-based image).

```bash
make oci2initramfs-deps
export PATH="$(go env GOPATH)/bin:$PATH"
./scripts/oci2initramfs.bash python:3.13-alpine initramfs.cpio.gz python --version
./gokvm boot -k ./bzImage -i ./initramfs.cpio.gz
```

Supply the command and arguments explicitly. The generated `/init` runs the
command as root from `/` with a standard `PATH` and powers off the guest when
it finishes. The example kernel can halt at poweroff, and the host `gokvm`
process may need to be stopped separately.

## Go package

This project includes a thin wrapper for the KVM API using ioctl. Please refer to the following link to use it.

https://pkg.go.dev/github.com/bobuhiro11/gokvm

## Reference

Thanks to the many useful resources on KVM, this project was able to boot Linux on a virtual machine.

- [The Definitive KVM API Documentation](https://docs.kernel.org/virt/kvm/api.html#)
- [Using the KVM API, lwn.net](https://lwn.net/Articles/658511/)
- [kvmtest.c, lwn.net](https://lwn.net/Articles/658512/)
- [KVM tool](https://git.kernel.org/pub/scm/linux/kernel/git/will/kvmtool.git/about/)
- [kvm-hello-world](https://github.com/dpw/kvm-hello-world)
- [linux kvm-api: types,structures, consts](https://github.com/torvalds/linux/blob/master/include/uapi/linux/kvm.h)
- [aghosn/kvm.go](https://gist.github.com/aghosn/f72c8e8f53bf99c3c4117f49677ab0b9)
- [KVM HOST IN A FEW LINES OF CODE](https://zserge.com/posts/kvm/)
- [zserge/kvm-host.c](https://gist.github.com/zserge/ae9098a75b2b83a1299d19b79b5fe488)
- [CS 695: Virtualization and Cloud Computing, cse.iitb.ac.in](https://www.cse.iitb.ac.in/~cs695/)
- [The Linux/x86 Boot Protocol, kernel.org](https://www.kernel.org/doc/html/latest/x86/boot.html)
- [Build and run minimal Linux / Busybox systems in Qemu](https://gist.github.com/chrisdone/02e165a0004be33734ac2334f215380e)
- [kvm_cost.go, google/gvisor](https://github.com/google/gvisor/blob/master/pkg/sentry/platform/kvm/kvm_const.go)
- [Serial UART information, www.lammertbies.nl](https://www.lammertbies.nl/comm/info/serial-uart)
- [Virtual I/O Device (VIRTIO) Version 1.1](https://docs.oasis-open.org/virtio/virtio/v1.1/csprd01/virtio-v1.1-csprd01.html)
- [rust-vmm/vm-virtio](https://github.com/rust-vmm/vm-virtio/tree/main/crates/virtio-queue)
- [ハイパーバイザの作り方～ちゃんと理解する仮想化技術～ 第１１回 virtioによる準仮想化デバイス その１「virtioの概要とVirtio PCI」](https://syuu1228.github.io/howto_implement_hypervisor/part11.html)
- [ハイパーバイザの作り方～ちゃんと理解する仮想化技術～ 第１２回 virtioによる準仮想化デバイス その２「Virtqueueとvirtio-netの実現」](https://syuu1228.github.io/howto_implement_hypervisor/part12.html)
- [Xen PVH boot protocol](https://github.com/mirage/xen/blob/master/docs/misc/hvmlite.markdown)
- [Cloud Hypervisor](https://github.com/cloud-hypervisor/cloud-hypervisor)
