<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Raspberry Pi candidate inputs

The Pi 5 profile is experimental. It selects an existing overlay by digest and
expects an imager built with the HeimdallOS kernel. The overlay supplies board
boot files; it does not select or build the operating-system kernel. The imager
supplies GRUB from the unchanged upstream package.
No hardware boot has been verified. Acceptance remains `needs: Raspberry Pi 5 boards`.

The starting point is the mainline kernel from the pinned `siderolabs/pkgs`
recipe, including its existing upstream package patches. Do not add another
kernel fork until a measured failure requires a specific patch. The arm64
configuration already enables BCM2712 and RP1 components; configuration alone
does not prove that networking or storage works on a board.

| Input | Pinned source | Licence and scope |
| --- | --- | --- |
| Overlay installer and recipes | `siderolabs/sbc-raspberrypi` v0.3.0, commit `9fa9252cca1a832a6154e3f431927302bb09d9bb` | MPL-2.0; retain notices and source availability. |
| U-Boot | v2026.10, source archive SHA-256 `f943a88389c8fd70a6b0d061a88267465e143c7ca6ea2b75837ab20f5b60c739` | GPL-2.0; retain notices and corresponding source, including the overlay's patches. |
| GRUB EFI loader | v2.14, source archive SHA-256 `bc8d3c73535b8838d8c8e2654d73edc4e6ae8c8acdb45d5df5dc9a1547446d43`; `siderolabs/pkgs` recipe at `9465f9927445b6f8cac0ecad04d50d518350eacf` | GPL-3.0-or-later; retain corresponding source, recipe patches and notices. The package recipe is MPL-2.0. |
| Device trees | `raspberrypi/linux` stable_20260911, archive SHA-256 `5f1865774de3540137535802ac52c60b78227fa19d1254b781c3fe089677dceb` | Linux GPL-2.0 terms and per-file device-tree notices; retain source and overlay patches. |
| Pi 5 EEPROM boot firmware | Supplied by the board | Not bundled by this profile. Record the board's EEPROM version in hardware evidence. |

The OCI overlay index is
`ghcr.io/siderolabs/sbc-raspberrypi@sha256:6f4e52953e8f7742672f39075610810f5767bfc15347930205a0a7f62175b58e`.
Its arm64 manifest is
`sha256:1c220719e53811bce27f2ffacfb161e042a24beb8c95ce168fce569db1c6b159`.
The source for this profile is Apache-2.0. This does not relicense the overlay,
U-Boot, device trees, or kernel. Preserve the upstream source references with any
release image that contains them.

The overlay's Pi 5 installer explicitly copies only its Pi 5 device trees and
U-Boot. Pi 4 is a separate profile: it also needs Raspberry Pi binary firmware,
whose redistribution licence restricts use to Raspberry Pi devices and requires
the notices. It is not included in this change. CM5 shares the candidate Pi 5
path but needs its own hardware result; a Pi 5 result cannot establish CM5 support.

Source review:
[overlay licence](https://github.com/siderolabs/sbc-raspberrypi/blob/9fa9252cca1a832a6154e3f431927302bb09d9bb/LICENSE),
[Pi 5 installer](https://github.com/siderolabs/sbc-raspberrypi/blob/9fa9252cca1a832a6154e3f431927302bb09d9bb/installers/rpi_5/src/main.go),
[component versions and checksums](https://github.com/siderolabs/sbc-raspberrypi/blob/9fa9252cca1a832a6154e3f431927302bb09d9bb/Pkgfile),
[U-Boot licence](https://github.com/u-boot/u-boot/blob/v2026.10/Licenses/README),
[device-tree source licence](https://github.com/raspberrypi/linux/blob/stable_20260911/COPYING).

The successful candidate run used GRUB package
`ghcr.io/siderolabs/grub@sha256:008200f8844f8d749bd78b3dddc43881858e771f4429f99040962dffef521e59`.
The workflow pins that same digest. Its source is the [GNU GRUB archive](https://ftp.gnu.org/gnu/grub/grub-2.14.tar.xz);
the [pinned recipe](https://github.com/siderolabs/pkgs/blob/9465f9927445b6f8cac0ecad04d50d518350eacf/grub/pkg.yaml)
records GPL-3.0-or-later and applies the retained upstream package patches.

## Hardware acceptance procedure

Use the candidate image on a spare card and a dedicated test board. Record the
board model, revision, memory size, power supply, EEPROM version, storage, image
digest, kernel digest, and extension digest. Configure a test cluster and retain
the local client configuration securely.

`hack/heimdall/kernel/rpi5-hardware-check.sh` takes the node IP, a local client
configuration path, the expected `kernel.release` from the build, and a new
evidence directory. It checks the board identity and running kernel, collects
network, disk and boot logs, and waits for cluster health. Run it after a cold
boot and again after upgrading to the candidate. Its script has not yet been
run on hardware.

Also test ten cold boots, ten reboots, Ethernet traffic under load, the intended
SD/NVMe/USB storage, and upgrade/rollback with an actual workload. Check the signed
example module, an unsigned copy, and a copy signed with a different key on the
candidate kernel. Acceptance requires the signed copy to load and both negative
cases to fail. Retain the serial or HDMI recording and all error output. A generic
QEMU virt boot covers the operating system, not the Pi bootloader, RP1 or EEPROM.
