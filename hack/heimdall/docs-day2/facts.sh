#!/bin/bash
# Collects what the explanation page about upgrades needs, without recording.
# usage: facts.sh LABEL
export PATH=$HOME/bin:$PATH
out=$HOME/out/facts-$1.txt
{
  for cmd in "version --short" "get discoveredvolumes" "get volumestatus" "get metakeys" "read /proc/cmdline" "get bootedentry" ; do
    echo "### talosctl -n 10.5.0.5 $cmd"
    talosctl -n 10.5.0.5 $cmd 2>&1
  done
  echo "### dmesg (filtered)"
  talosctl -n 10.5.0.5 dmesg 2>&1 | grep -iE 'upgrade|install|kexec|grub|boot entry|rollback|bootloader|A/B|BOOT-' | tail -n 80
  echo "### machined log (filtered)"
  talosctl -n 10.5.0.5 logs machined 2>&1 | grep -iE 'upgrade|install|kexec|grub|rollback|bootloader|reboot' | tail -n 80
} > "$out" 2>&1
sudo cp $HOME/.talos/clusters/ops/ops-worker-1.log $HOME/out/console-worker-$1.log 2>/dev/null
sudo chown $USER: $HOME/out/console-worker-$1.log 2>/dev/null
true
