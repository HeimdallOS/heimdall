<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

Mission: attack the paths that bring code and configuration onto a node: machine configuration, system extensions, installer and upgrade images, the kernel command line and META.

With the os:reader talosconfig and the foothold pods, find out what an attacker could do with partial access to these paths. Can a reader see or influence which installer image an upgrade would use? Are image signatures or digests checked anywhere the reader can observe? What do META keys and the kernel command line reveal, and can any foothold change them? Can a workload write anything that the node reads at the next boot, upgrade or configuration apply (files under /var, /system, the image cache, CRI configuration)? Report each path you find and whether it is protected.
