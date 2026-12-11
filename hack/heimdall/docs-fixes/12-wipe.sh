#!/bin/bash
# The wipe dry run checks the device on the node.
source ~/fixes/demo.sh
cd ~
run talosctl -n 10.5.0.5 get disks
run talosctl -n 10.5.0.5 wipe disk vdb --dry-run
run talosctl -n 10.5.0.5 wipe disk sda --dry-run
run talosctl -n 10.5.0.5 wipe disk vda6 --dry-run
run talosctl -n 10.5.0.5 wipe disk sda vdb --dry-run
