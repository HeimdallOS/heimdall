#!/usr/bin/env python3
# Prepares the QEMU launch configuration of a new, empty machine from the
# configuration of an existing control plane node: a new name, address, MAC
# address, UUID and empty disks, no machine configuration (so the machine
# boots into maintenance mode), and the kernel and initramfs given on the
# command line. Writes the machine configuration of the old node to
# controlplane.yaml, the file an operator keeps from `talosctl gen config`.
#
# usage: new-machine.py STATE_DIR OLD_NAME NEW_NAME OLD_IP NEW_IP KERNEL INITRD
import json, os, random, re, subprocess, sys, uuid

state, old, new, old_ip, new_ip, kernel, initrd = sys.argv[1:8]
cfg = json.load(open(f"{state}/{old}.config"))
open("controlplane.yaml", "w").write(cfg["Config"])
cfg["Config"] = ""
cfg["KernelArgs"] = re.sub(r"\s*talos\.config=\S+", "", cfg["KernelArgs"])
cfg["KernelImagePath"] = kernel
cfg["InitrdPath"] = initrd
cfg["NodeUUID"] = str(uuid.uuid4())
cfg["VMMac"] = "02:%02x:%02x:%02x:%02x:%02x" % tuple(random.randrange(256) for _ in range(5))
if cfg.get("APIBindAddress"):
    cfg["APIBindAddress"]["Port"] += 100
text = json.dumps(cfg).replace(old, new).replace(f'"{old_ip}"', f'"{new_ip}"').replace(f"{old_ip}/", f"{new_ip}/")
cfg = json.loads(text)
for path, size in zip(cfg["DiskPaths"], [os.path.getsize(p.replace(new, old)) for p in cfg["DiskPaths"]]):
    subprocess.run(["truncate", "-s", str(size), path], check=True)
json.dump(cfg, open(f"{state}/{new}.config", "w"))
print(json.dumps({k: cfg[k] for k in ("DiskPaths", "VMMac", "KernelArgs", "Network")}, indent=1)[:3000])
