# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/tut/heimdallos
run sudo --preserve-env=HOME talosctl cluster destroy --name first
