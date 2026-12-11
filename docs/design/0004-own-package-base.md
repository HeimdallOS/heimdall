<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Design 0004: build the root filesystem from our own package base

Status: in review
Tier: 2 (changes where every file of the root filesystem comes from)
Tracking: HeimdallOS/heimdall#72
Repositories: HeimdallOS/heimdall, HeimdallOS/pkgs

## Summary

HeimdallOS builds its root filesystem from software packaged by Sidero Labs, so every fix, version bump and build option in it waits for Sidero's release.
With this design the userspace of the root filesystem (the C library, the disk and network tools, udev, containerd, runc, the CNI plugins and their libraries) is built from our own recipes in HeimdallOS/pkgs, under Apache-2.0, and published at `ghcr.io/heimdallos/pkgs`.
The Sidero build stays available with one switch, `make BASE=sidero`, next to `make BASE=heimdall`, and both run the same machined code and the same tests.
A generated manifest of the root filesystem is the contract between machined and the packages under it, and CI compares our build with the Sidero one on every run.
The kernel moves last, together with our own extensions for kernel modules, because module extensions only load on the kernel they were built for.

## Glossary

- **Package**: a container image that holds the files of one upstream project (for example e2fsprogs) laid out as the root filesystem expects them. The image build of HeimdallOS copies packages into the root filesystem with `COPY --from`.
- **Package base**: the set of packages one image is built from. Today there is one, Sidero's, at `ghcr.io/siderolabs/<package>:v1.15.0`.
- **Root filesystem**: the read-only squashfs image inside the initramfs that every node runs from. machined is its `/usr/bin/init`.
- **Base manifest**: a text file generated from a built root filesystem that lists every path with its type, mode and link target, the dynamic loader and needed libraries of every program, and the version of every package. It leaves out content hashes, so two builds differ only where the contract does.
- **Extension**: a system extension, a squashfs image laid over the root filesystem at boot. The extension format is part of the code HeimdallOS keeps from Talos.
- **Module extension**: an extension that carries kernel modules, such as the NVIDIA driver, DRBD or ZFS.
- **Edge**: the channel for images that are built and published for testing, not for production.

## Context and problem

The image build in `Dockerfile` copies 58 package images. Thirty-eight of them end up in the root filesystem; the other twenty are the kernel, firmware, boot loaders and the tools the imager uses to write disk images (grub, sd-boot, iPXE, mtools, xorriso, squashfs-tools and others).
The root filesystem of v1.15.0-dev.8 has 1,157 paths and 57 ELF files: 47 programs and libraries linked dynamically against musl through `/lib/ld-musl-x86_64.so.1`, and 10 static ones (machined, containerd, its shim, runc and the CNI plugins).

All of it is built by Sidero Labs from recipes in `siderolabs/pkgs`, `siderolabs/tools` and `siderolabs/toolchain`, and published under tags that follow their releases.
This has three costs for HeimdallOS:

- A fix in a package reaches our nodes only after Sidero releases it. When a CVE is published for OpenSSL or runc, we cannot ship the fixed version on our own schedule.
- We cannot change a build option or add a package that Sidero does not want: for example libarchive in v1.15.0 needs `liblzma.so.5`, which the root filesystem does not contain, and only a new Sidero release can fix that.
- Our release depends on images we do not control. If Sidero moves, retags or stops publishing them, HeimdallOS cannot be built.

Forking Sidero's recipe repositories would remove the third cost but not the first two in spirit, and it would keep the recipes under MPL-2.0 and tie us to their build tool, bldr. We want recipes we write and license ourselves.

## Goals

- Every userspace package of the root filesystem is built from a recipe in HeimdallOS/pkgs that we wrote, licensed under Apache-2.0, without copying, adapting or reading Sidero's recipes.
- `make BASE=sidero` and `make BASE=heimdall` both build a bootable image from the same commit of HeimdallOS/heimdall, and the default stays `sidero` until the rollout plan below says otherwise.
- `hack/heimdall/base-manifest.sh` prints the base manifest of any built image, and CI shows every difference between the two bases.
- A weekly workflow builds the installer on our base, compares its manifest with the newest release and runs the QEMU integration tests on it.
- Images built on our base are published only as `-edge` until the full integration suite and the first scenarios pass on them.

## Non-goals

- Forking or reusing `siderolabs/pkgs`, `tools`, `toolchain`, `bldr`, `extensions` or `overlays`.
- Replacing the kernel, the firmware, the boot loaders or the imager tools in the first phase. They stay at `PKGS_PREFIX` for both bases.
- Replacing `ghcr.io/siderolabs/tools` in the first phase. It is the build environment of machined and of the image build itself; nothing from it reaches a node except the SPDX document of Go, so it does not change the root filesystem.
- Producing files that are byte-for-byte identical with Sidero's. Compatibility means the same paths, modes, links, libraries and versions, not the same bytes.
- Removing `BASE=sidero`. It stays available as long as we want to compare with it or fall back to it.

## User stories

- As a HeimdallOS maintainer, I bump OpenSSL in HeimdallOS/pkgs the day a CVE is published, so that the next edge image carries the fix without waiting for another project's release.
- As a contributor, I run `make BASE=heimdall initramfs` and `hack/heimdall/base-manifest.sh _out/initramfs-amd64.xz`, so that I can see what my package change does to the root filesystem before I open a pull request.
- As an operator testing HeimdallOS, I install `ghcr.io/heimdallos/installer:v1.15.0-heimdall-base.<date>-edge` on a test cluster, so that I can report problems before the default changes.
- As an operator who runs the NVIDIA or DRBD extension from Sidero, I keep using it on images of either base during the first phase, because both bases ship Sidero's kernel.

## Proposal

### The contract: the base manifest

machined does not depend on how a package was built. It depends on what the root filesystem contains: that `/usr/bin/mkfs.xfs` exists and runs, that `/usr/lib/udev/rules.d` holds the rules it expects, that `/usr/bin/modprobe` is kmod, that runc and containerd are the versions the CRI configuration was written for.
The base manifest makes that dependency explicit and checkable.

`hack/heimdall/base-manifest.sh <source>` takes an imager image reference, an initramfs file or an unpacked directory, unpacks the squashfs and prints three sections:

```text
## paths
path	/usr/bin/mkfs.xfs	f	755	root:root
path	/usr/lib/libc.so	l	777	root:root	-> /usr/lib/ld-musl-x86_64.so.1
## elf
elf	/usr/bin/mke2fs	interp	/lib/ld-musl-x86_64.so.1
elf	/usr/bin/mke2fs	needed	libext2fs.so.2
elf	/usr/bin/runc	static
## packages
package	runc	v1.6.0
package	systemd-udevd	262.2
```

The package versions come from the SPDX documents in `/usr/share/spdx`, which every package writes.
`base-manifest.sh diff <a> <b>` prints a unified diff of two manifests after dropping the lines that differ between any two builds (the HeimdallOS and Go versions), listed in `hack/heimdall/base-manifest.ignore`.
The script reads only built images, so comparing with Sidero's base uses Sidero's published outputs, never its recipes.

### Two bases in the Makefile

Every package the Dockerfile copies already has its own variable, `PKG_<NAME>`, which defaults to `$(PKGS_PREFIX)/<name>:$(PKGS)`.
`BASE=heimdall` sets the 38 variables of the root filesystem packages to `$(HEIMDALL_PKGS_PREFIX)/<name>:$(HEIMDALL_PKGS)`, that is `ghcr.io/heimdallos/pkgs/<name>:v0.1.0` today, before the defaults apply. The kernel, firmware, boot loader and imager packages keep their Sidero defaults.
Any variable can still be overridden on the command line, so a contributor can test one new package on top of either base:

```sh
make BASE=heimdall initramfs
make BASE=sidero PKG_OPENSSL=ghcr.io/heimdallos/pkgs/openssl:<tag> initramfs
```

An unknown value of `BASE` stops the build with an error that names the two valid values.

### The package repository

HeimdallOS/pkgs holds one Dockerfile per package and a `docker-bake.hcl` that says which package builds against which.
Each recipe pins the upstream version and the SHA-256 of the release archive in build arguments; `hack/fetch.sh` stops the build if the checksum does not match.
The build environment is Alpine's compiler and build tools with our own musl, built from source first, laid over Alpine's. Packages link against our `libc.so`, so they need nothing from Alpine at run time, and Alpine provides tools, never files of a package. libgcc and, for the AppArmor parser, the C++ runtime are linked statically, because the root filesystem has neither.
Every library a package links against is one of our packages: e2fsprogs builds against our util-linux, cryptsetup against our LVM2, OpenSSL, json-c and popt.
`hack/finish.sh` moves files installed under `/bin`, `/sbin` or `/lib` to `/usr`, because those are links in the root filesystem and a real directory in a package would replace the link, and writes the SPDX document.

To start, every package pins the upstream version that Sidero's v1.15.0 packages report in their SPDX documents, so the first comparison shows differences of layout and build options, not of versions.
After that, versions move on our schedule.

The `build` workflow of HeimdallOS/pkgs runs on our self-hosted runners and builds amd64 packages one at a time in dependency order, and writes the build time of each package to the job summary. It then assembles the packages as the root filesystem does and checks, in a chroot, that every program finds its libraries and that the programs machined runs start. Finally it compares the file list of each package with Sidero's image of the same name.
Pushes to `main` publish `ghcr.io/heimdallos/pkgs/<name>:<commit>` and `:edge`; a tag `vX.Y.Z` publishes `:vX.Y.Z`, which is what `HEIMDALL_PKGS` pins.
Each job creates a BuildKit builder of its own and removes it at the end, so the runner's disk keeps no build cache; the cache of every package lives in the GitHub Actions cache, and an unchanged package costs a cache lookup.
Our runners are amd64 machines, so arm64 packages wait for an arm64 runner. Until then `BASE=heimdall` builds amd64 images only, which is also what the QEMU tests boot.

### Phases

**Phase 1: userspace, Sidero's kernel.** The 38 packages of the root filesystem: musl, zlib-ng, zstd, OpenSSL, PCRE2, libcap, libattr, libaio, inih, jansson, json-c, libmnl, libnftnl, popt, liburcu, libucontext, libsepol, libselinux, libarchive, ISA-L (igzip), util-linux, e2fsprogs, xfsprogs, dosfstools, cryptsetup, LVM2, mdadm, iptables, nftables, kmod, systemd-udevd, AppArmor, containerd, runc, the CNI plugins, the flannel CNI plugin, the CA bundle and the directory tree.
The kernel and its modules still come from Sidero, so every extension that runs on HeimdallOS today keeps running.
Extensions without kernel modules keep working on our userspace, because they depend on the extension format, which is part of the Talos code we keep, and on the paths of the root filesystem, which the manifest checks.

**Phase 2: the build tools and the imager.** The packages the imager uses (grub, sd-boot, iPXE, mtools, xorriso and its libraries, squashfs-tools, qemu-tools, tar, xz, pigz) and the build environment of machined, which replaces `ghcr.io/siderolabs/tools`.

**Phase 3: the kernel.** Sidero signs the modules of its kernel with a key created for each kernel build and enforces the signature, and a module extension carries modules built against that exact kernel. Sidero's module extensions (NVIDIA, DRBD, ZFS and the rest) therefore load only on Sidero's kernel.
Switching the kernel means shipping our own module extensions in the same release, built and signed against our kernel; otherwise every user of a module extension would lose it on upgrade.
The kernel configuration and the build of out-of-tree modules can start from kuberoot (`kuberoot-dev/kuberoot`, Apache-2.0), which already builds a kernel from configuration fragments and signs the NVIDIA and DRBD modules it builds for it.

### Release channels

1. **Edge only.** The `own-base` workflow builds the installer with `BASE=heimdall` every Saturday, compares its manifest with the newest release, and runs the short QEMU integration tests. When they pass on a scheduled run, it publishes `installer`, `installer-base` and `imager` as `v1.15.0-heimdall-base.<date>-edge`. Releases stay on Sidero's base.
2. **Side by side.** Once the full integration suite and the first scenarios (upgrade from Talos, reset, discovery) pass on our base, every release publishes both: the Sidero-based images under the usual tags and our base under `<version>-heimdall-base`.
3. **Default flip.** After two minor releases side by side without a regression found only on our base, `BASE` defaults to `heimdall`, and Sidero's base becomes the variant.

## Alternatives considered

### melange and apko

melange (Apache-2.0) builds APK packages from YAML recipes, and apko assembles images from APKs. Together they give per-package SBOMs, reproducible builds and a large set of example recipes in Wolfi.
We do not choose them now, for three reasons. The image build of HeimdallOS consumes OCI images per package with `COPY --from`, so APKs would need one more step to become images, and the comparison with Sidero's images would compare a converted artifact. melange runs its builds in bubblewrap or a container runner, which needs privileges our build pods do not have and adds a second build system next to BuildKit, which the image build already uses. And Wolfi's recipes target glibc, so their value as examples is small for a musl root filesystem.
If we later want a package manager on nodes or in extensions, melange is the first thing to reconsider.

### The kernel pipeline of kuberoot

kuberoot builds its kernel, its initramfs and its out-of-tree modules with shell scripts (`scripts/build-kernel.sh`, `build-nvidia.sh`, `build-drbd.sh`) in a Debian builder. The scripts are Apache-2.0 and already solve configuration fragments and module signing.
They are not a fit for userspace packages: they build one large artifact on a long-lived builder rather than many small cached images, and kuberoot links its userspace against glibc.
We reuse them in phase 3, wrapped in a Dockerfile of HeimdallOS/pkgs, for the kernel and the module extensions.

### Plain Dockerfiles with BuildKit (chosen)

One Dockerfile per package, `docker buildx bake` for the dependencies between them, and the GitHub Actions cache for incremental builds.
It is the tool the image build of HeimdallOS already uses, so a contributor learns nothing new; its output is exactly the OCI image the Dockerfile of heimdall copies; BuildKit caches each package separately, so a change rebuilds only that package and the ones built against it; and checksums of the sources are checked by our own `fetch.sh`.
What we give up is a package manager and the dependency resolution it would bring; we do not need either for an immutable image with 38 packages.

### Alpine's binary packages

Installing Alpine's packages with apko would be the fastest way to a musl userspace. It is not our package base: versions, build options and fixes would follow Alpine's releases instead of Sidero's, Alpine's libc has a different soname (`libc.musl-x86_64.so.1`), and its layout uses `/lib` and `/sbin`, so every program would differ in the manifest.

## Quality attributes

- **Compatibility.** Every difference in the base manifest between the two bases is either removed or explained in HeimdallOS/pkgs (as the libarchive and lzma case is). Checked weekly by the `own-base` workflow.
- **Build time.** A change to one package rebuilds that package and the ones built against it, not the whole set. The job summary of the `build` workflow lists the time of every package; the full set builds in under two hours on one runner.
- **Supply chain.** Every source archive is pinned by SHA-256, the Alpine image by digest and Go by the checksum go.dev publishes. A mismatch stops the build; `fetch.sh` is the only download path in a recipe.
- **Time to fix.** A version bump of one package reaches an edge image in the next weekly run, and in a manual run of `own-base` the same day.

## Compatibility and upgrade

A node runs one root filesystem at a time and replaces it whole on upgrade, so a node never mixes packages of two bases.
Upgrading a node from an image on Sidero's base to one on ours, and back, is an ordinary `talosctl upgrade --image`; the state partition, the machine configuration and the API are the same.
A cluster may run nodes of both bases at once, because they serve the same API and run the same machined.
Extensions without kernel modules work on both bases in every phase. Module extensions from Sidero work on both bases until phase 3, and phase 3 ships our module extensions in the same release that changes the kernel.

## Security

The recipes download sources from upstream release servers and verify each archive against a pinned SHA-256 before unpacking it.
Packages build on our self-hosted runners in a builder created for the job and removed after it; pull requests build and test but do not publish, and only pushes to `main` and tags in HeimdallOS/pkgs push images, with the workflow's own token.
The SPDX document of every package names its upstream version, license, download location and, where one exists, its CPE, so vulnerability scanners that read the image SBOM find our packages as they find Sidero's.
Signing the package images with cosign, as the release workflow signs the installer, follows when the packages leave edge.

## Operational readiness

Our base is turned on per build with `BASE=heimdall` and off by leaving the default.
If an edge image on our base misbehaves, the rollback is the same image on Sidero's base, built from the same commit, and `talosctl upgrade` to it.
The signals are the job summaries: per-package build times and file comparisons in HeimdallOS/pkgs, and the manifest diff and integration result in the `own-base` workflow of heimdall, whose artifacts keep both manifests for 30 days.

## Test plan

- **Each package:** builds for amd64 in the `build` workflow of HeimdallOS/pkgs. Pass: the package builds and its file list is in the comparison table.
- **The assembled set:** `make smoke` in HeimdallOS/pkgs. Pass: every dynamically linked file resolves all its libraries in a chroot of our packages, and mke2fs, e2fsck, mkfs.xfs, xfs_repair, mkfs.fat, cryptsetup, veritysetup, mdadm, iptables, nft, udevadm, modprobe, apparmor_parser, containerd, runc and igzip start.
- **The root filesystem:** the base manifest diff in the `own-base` workflow. Pass for phase 1: no line differs without an entry that explains it.
- **A cluster:** the short integration tests on a QEMU cluster of one control plane and one worker, booted from the installer on our base, in the same workflow. Pass: the tests succeed.
- **Promotion to side by side:** the full integration suite and the first scenarios on our base.

## Risks

1. systemd-udevd behaves differently on musl than Sidero's build, and a disk or network rule does not fire. Mitigation: the manifest lists every rule file and helper; the integration tests attach disks and NICs.
2. A package links a library the root filesystem does not carry, as Sidero's libarchive does. Mitigation: the smoke test resolves every `NEEDED` entry in a chroot of our packages and fails on a missing one.
3. Our musl overlay on Alpine changes the C library of the build tools and breaks a build in a way unrelated to the package. Mitigation: musl keeps its ABI; the toolchain is a separate image, so a failure points at it, and Alpine is pinned by digest.
4. An upstream release server is unreachable or changes an archive. Mitigation: the checksum stops the build instead of building something else; the libaio recipe already uses Debian's mirror of the same release because pagure.io refuses connections from some networks.
5. Users of module extensions upgrade to our kernel before our module extensions exist. Mitigation: the kernel is the last phase, and it ships together with our module extensions.
6. Our base drifts from Sidero's versions and a Talos patch we pick up assumes a newer package. Mitigation: the manifest diff shows version differences weekly; bumps follow Sidero's versions until the default flips.

## Decisions

- **Plain Dockerfiles with BuildKit for packages.** Confirmation: every recipe is `packages/<name>/Dockerfile`, built by `docker buildx bake` in the `build` workflow.
- **Alpine as the bootstrap toolchain, our musl as the C library.** Confirmation: the smoke test runs every program in a chroot that contains only our packages.
- **Versions follow Sidero's until the default flips.** Confirmation: the package section of the manifest diff.
- **Packages build on the self-hosted runners, in a builder that lives only for the job.** Confirmation: `runs-on` and the `setup-buildx-action` step of `HeimdallOS/pkgs/.github/workflows/build.yaml`.

## Open questions

- arm64 packages and images on our base need an arm64 runner; building them under emulation on the amd64 runners would take many hours per run. Owner: the maintainers; decide before the side-by-side stage.
