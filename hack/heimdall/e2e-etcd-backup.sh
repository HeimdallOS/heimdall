#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Run only on a disposable QEMU runner with branch images. The first
# machine configuration, the age identity and the HMAC key stay outside the recording.
set -euo pipefail
umask 077
root=$PWD
ctl="$root/_out/talosctl-linux-amd64"
kubectl="$root/_out/kubectl"
machine=172.20.1.2
endpoint=https://172.20.1.1:19000
name=e2e-backup
work=$(mktemp -d /tmp/backup.XXXXXXXX)
export HOME="$work" KUBECONFIG="$work/kubeconfig"
cd "$work"
destroy() { "$ctl" cluster destroy --provisioner qemu --name "$name"; }
cleanup() {
  destroy >/dev/null 2>&1 || true
  if [[ -s "$work/container" ]]; then docker rm -f "$(cat "$work/container")" >/dev/null || true; fi
  cd /
  rm -rf "$work"
}
trap cleanup EXIT
# retry repeats a command for up to 10 minutes and prints its last output when it never succeeds.
# ATTEMPT is the time limit of one attempt in seconds.
retry() {
  local end=$((SECONDS + 600))
  until timeout "${ATTEMPT:-25}" "$@" >"$work/attempt.log" 2>&1; do
    (( SECONDS < end )) || { echo "timed out waiting for: ${*##*/}"; tail -5 "$work/attempt.log"; return 1; }
    sleep 5
  done
}
create() {
  mkdir "$work/$1"
  cd "$work/$1"
  "$ctl" cluster create dev --name "$name" --controlplanes 1 --workers 0 \
    --cidr 172.20.1.0/24 --cpus 4 --memory 6144 --disk 12288 --disk-preallocate=false \
    --with-uefi=false --install-image "${IMAGE_REGISTRY:?}/${USERNAME:?}/installer:${TAG:?}" \
    --vmlinuz-path "$root/_out/vmlinuz-amd64" --initrd-path "$root/_out/initramfs-amd64.xz" \
    --cni-bundle-url "$root/_out/talosctl-cni-bundle-amd64.tar.gz" \
    --config-patch "@$root/hack/heimdall/e2e-local-registry.yaml" \
    --skip-kubeconfig --skip-injecting-config --with-apply-config="$2" --wait="$2" --wait-timeout 25m
}

echo 'Creating a control plane and a deployment'
create original true
cp "$HOME/.talos/config" "$work/original.config"
"$ctl" -n "$machine" kubeconfig "$KUBECONFIG" --force
"$kubectl" create deployment marker --image=registry.k8s.io/pause:3.10
"$kubectl" patch deployment marker --type merge -p '{"spec":{"template":{"spec":{"tolerations":[{"operator":"Exists"}]}}}}'
"$kubectl" rollout status deployment/marker --timeout=5m
uid=$("$kubectl" get deployment marker -o jsonpath='{.metadata.uid}')

mkdir "$work/certs"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=storage \
  -addext subjectAltName=IP:172.20.1.1 -keyout "$work/certs/private.key" -out "$work/certs/public.crt" 2>/dev/null
age-keygen -o "$work/identity" 2>/dev/null
recipient=$(age-keygen -y "$work/identity")
openssl rand -hex 32 >"$work/hmac-key"
AWS_ACCESS_KEY_ID=$(openssl rand -hex 10)
AWS_SECRET_ACCESS_KEY=$(openssl rand -hex 24)
export AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
export ROOT_ACCESS_KEY_ID="$AWS_ACCESS_KEY_ID" ROOT_SECRET_ACCESS_KEY="$AWS_SECRET_ACCESS_KEY"
mkdir -p "$work/storage/objects" "$work/storage/meta"
chown -R 65534:65534 "$work/certs" "$work/storage"
docker run -d --network host --user 65534:65534 -e ROOT_ACCESS_KEY_ID -e ROOT_SECRET_ACCESS_KEY \
  -v "$work/certs:/certs:ro" -v "$work/storage:/data" \
  "ghcr.io/versity/versitygw:v1.12.0@sha256:6c597c8e9f7aa4ea25ebc1c414349949d1b385a08eac84705e1ec2a876bb8158" \
  --quiet --port 172.20.1.1:19000 --cert /certs/public.crt --key /certs/private.key \
  posix --sidecar /data/meta /data/objects >"$work/container"
unset ROOT_ACCESS_KEY_ID ROOT_SECRET_ACCESS_KEY
export AWS_DEFAULT_REGION=us-east-1 AWS_CA_BUNDLE="$work/certs/public.crt"
cat >"$work/bucket.py" <<'PY'
"""Usage: bucket.py ENDPOINT create | bucket.py ENDPOINT list NUMBER | bucket.py ENDPOINT copy KEY NEWKEY

list prints the snapshots, the oldest first, and fails when there are fewer than NUMBER.
"""
import os
import sys
import boto3

client = boto3.client("s3", endpoint_url=sys.argv[1], verify=os.environ["AWS_CA_BUNDLE"])
if sys.argv[2] == "create":
    client.create_bucket(Bucket="snapshots")
elif sys.argv[2] == "copy":
    original = client.get_object(Bucket="snapshots", Key=sys.argv[3])
    client.put_object(Bucket="snapshots", Key=sys.argv[4], Body=original["Body"].read(), Metadata=original["Metadata"])
else:
    objects = client.list_objects_v2(Bucket="snapshots").get("Contents", [])
    snapshots = sorted((obj["LastModified"], obj["Key"]) for obj in objects if obj["Key"].endswith(".db.age"))
    if len(snapshots) < int(sys.argv[3]):
        sys.exit(f"{len(snapshots)} snapshots in the bucket")
    print("\n".join(key for _, key in snapshots))
PY
bucket=(/usr/bin/python3 "$work/bucket.py" "$endpoint")
retry "${bucket[@]}" create
cat >"$work/patch.yaml" <<EOF
apiVersion: v1alpha1
kind: TrustedRootsConfig
name: backup
certificates: |
$(sed 's/^/    /' "$work/certs/public.crt")
---
apiVersion: v1alpha1
kind: InlineDataVolumeConfig
name: snapshot
secret: true
files:
  accessKeyID:
    contents: "$AWS_ACCESS_KEY_ID"
  secretAccessKey:
    contents: "$AWS_SECRET_ACCESS_KEY"
  hmacKey:
    contents: "$(cat "$work/hmac-key")"
---
apiVersion: v1alpha1
kind: EtcdBackupConfig
endpoint: $endpoint
region: us-east-1
bucket: snapshots
interval: 1m
keep: 2
credentialsSecret: snapshot
recipients:
  - $recipient
EOF
enable_backups() {
  "$ctl" -n "$machine" patch machineconfig --mode=no-reboot --patch "@$work/patch.yaml" >"$work/patch.log" 2>&1 ||
    { cat "$work/patch.log"; return 1; }
}

# check_process fails unless the uploads ran in the etcd-backup process without an SELinux denial.
# The node runs in permissive mode, where the kernel logs what a node with enforcing=1 would refuse.
check_process() {
  local audit denials
  "$ctl" -n "$machine" logs etcd-backup | tee "$work/process.log" | grep 'saved snapshot' | tail -2 ||
    { cat "$work/process.log"; return 1; }
  audit=$("$ctl" -n "$machine" logs auditd)
  [[ -n "$audit" ]] || { echo 'the audit log is empty, so it cannot show SELinux denials'; return 1; }
  denials=$(grep -E 'avc: +denied ' <<<"$audit" | grep -E 'etcd_backup|etcd-backup' || true)
  [[ -z "$denials" ]] || { echo "SELinux would refuse the backup in enforcing mode: $denials"; return 1; }
  echo 'SELinux denials for etcd-backup: none'
}

echo 'Enabling scheduled snapshots and waiting for two encrypted objects'
enable_backups
retry "${bucket[@]}" list 2
check_process
echo 'Deleting the cluster and its disks'
destroy
echo 'Creating an empty machine and applying the original configuration'
create replacement false
# the storage service listens on the address of the cluster bridge, which has just come back
retry "${bucket[@]}" list 2
"${bucket[@]}" list 2 | tee "$work/before"
[[ $(wc -l <"$work/before") == 2 ]] || { echo 'keep: 2 should leave two snapshots'; exit 1; }
key=$(tail -1 "$work/before")
export TALOSCONFIG="$work/original.config"
retry "$ctl" --nodes "$machine" --endpoints "$machine" apply-config --insecure --file "$work/original/controlplane.yaml"
retry "$ctl" -n "$machine" version
restore=(env "SSL_CERT_FILE=$AWS_CA_BUNDLE" "$ctl" -n "$machine" bootstrap --recover-endpoint "$endpoint" --recover-region us-east-1
  --recover-identity "$work/identity" --recover-hmac-key "$work/hmac-key" --recover-from)
echo 'Restoring a copy of the latest snapshot under another name, which has to be refused'
"${bucket[@]}" copy "$key" renamed
if "${restore[@]}" s3://snapshots/renamed >"$work/renamed.log" 2>&1; then echo 'talosctl restored the renamed snapshot'; exit 1; fi
grep -F 'HMAC is not valid' "$work/renamed.log" || { cat "$work/renamed.log"; exit 1; }
echo 'Restoring the latest snapshot with talosctl bootstrap'
# the node refuses the bootstrap until its etcd service and its clock are ready
ATTEMPT=120 retry "${restore[@]}" "s3://snapshots/$key"
if grep -F 'the snapshot comes from' "$work/attempt.log"; then echo 'talosctl takes the cluster for another one'; exit 1; fi
retry "$kubectl" get deployment marker
"$kubectl" wait nodes --all --for=condition=Ready --timeout=10m
"$kubectl" rollout status deployment/marker --timeout=10m
[[ "$("$kubectl" get deployment marker -o jsonpath='{.metadata.uid}')" == "$uid" ]]
"$kubectl" get deployment marker
echo 'Restored the original deployment on fresh disks'
echo 'Enabling backups again: the restored cluster starts a series of its own'
enable_backups
retry "${bucket[@]}" list 4
check_process
"${bucket[@]}" list 4 >"$work/after"
head -2 "$work/after" | cmp - "$work/before" || { echo 'the restored cluster changed the earlier snapshots'; cat "$work/after"; exit 1; }
tail -n +3 "$work/after"
if tail -n +3 "$work/after" | grep -F "$(dirname "$key")/"; then echo 'the restored cluster continued the earlier series'; exit 1; fi
touch /tmp/e2e/etcd-backup.passed
