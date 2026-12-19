#!/bin/sh
# lifetime-vm.sh: build and boot a throwaway Ubuntu 24.04 VM under qemu/KVM
# for niwa's process-lifetime probe (TestBackgroundProcessLifetime).
#
# Run it once, as yourself, from a plain terminal outside any agent session:
#
#   sh lifetime-vm.sh <workdir> [branch] [ssh-port] [seed-port] [test]
#
#   <workdir>   a new or empty directory; everything the script writes goes
#               here (image, disk, seed, ssh key, logs). Nothing else on this
#               host is written, and nothing from your home goes into the VM.
#   branch      niwa branch the guest checks out (feat/wake-lifetime-probe)
#   ssh-port    host loopback port forwarded to the guest's ssh (2222)
#   seed-port   host loopback port the cloud-init seed is served on (8711)
#   test        the live probe to print the command for
#               (TestBackgroundProcessLifetime); TestDialogClearOnArmedHost
#               adds the seed, wake-on and arm steps before it
#
# It needs no sudo. It needs qemu-system-x86_64, qemu-img, curl, sha256sum,
# ssh, ssh-keygen and python3 on PATH, and read-write access to /dev/kvm.
#
# Steps: (1) download Ubuntu's SHA256SUMS and the noble cloud image and verify
# the checksum, exiting non-zero on a mismatch; (2) write a cloud-init NoCloud
# seed and serve it on 127.0.0.1 for the boot; (3) boot the VM under KVM;
# (4) cloud-init in the guest installs Go 1.26 (checksum verified) and Claude
# Code, checks out the branch and compiles the probe; (5) print the next steps.
# Logging Claude Code in is left to you: no credential is copied anywhere.

set -eu

die() { printf 'lifetime-vm: %s\n' "$*" >&2; exit 1; }

[ $# -ge 1 ] || die "usage: sh lifetime-vm.sh <workdir> [branch] [ssh-port] [seed-port] [test]"
WORK=$1
BRANCH=${2:-feat/wake-lifetime-probe}
SSH_PORT=${3:-2222}
SEED_PORT=${4:-8711}
TEST=${5:-TestBackgroundProcessLifetime}

GO_VERSION=1.26.0
CLAUDE_MIN=2.1.314
IMG_BASE=https://cloud-images.ubuntu.com/noble/current
IMG_NAME=noble-server-cloudimg-amd64.img
REPO_URL=https://github.com/tsukumogami/niwa.git

case $BRANCH in
  *[!A-Za-z0-9._/-]*|'') die "branch name has characters this script won't pass on: $BRANCH" ;;
esac
case $SSH_PORT$SEED_PORT in *[!0-9]*) die "ports must be numbers" ;; esac
case $TEST in
  Test*) ;;
  *) die "the test name must start with Test: $TEST" ;;
esac
case $TEST in
  *[!A-Za-z0-9_]*) die "test name has characters this script won't pass on: $TEST" ;;
esac
case $WORK in *[!A-Za-z0-9._/-]*) die "keep <workdir> to letters, digits and . _ / -, so the commands it prints copy cleanly" ;; esac

for c in qemu-system-x86_64 qemu-img curl sha256sum ssh ssh-keygen python3; do
  command -v "$c" >/dev/null 2>&1 || die "$c isn't on PATH"
done
[ -r /dev/kvm ] && [ -w /dev/kvm ] || die "no read-write access to /dev/kvm; KVM is needed and this script won't use sudo"

mkdir -p "$WORK"
WORK=$(cd "$WORK" && pwd)
chmod 700 "$WORK"
[ ! -e "$WORK/qemu.pid" ] || die "$WORK/qemu.pid exists: a VM from an earlier run may still be up (kill \$(cat $WORK/qemu.pid)), or remove the file"
mkdir -p "$WORK/img" "$WORK/seed"

# (1) Image and checksum.
cd "$WORK/img"
curl -fsSL --proto '=https' -o SHA256SUMS "$IMG_BASE/SHA256SUMS"
if [ ! -f "$IMG_NAME" ]; then
  curl -fL --proto '=https' -o "$IMG_NAME.part" "$IMG_BASE/$IMG_NAME"
  mv "$IMG_NAME.part" "$IMG_NAME"
fi
want=$(awk -v n="*$IMG_NAME" '$2 == n || $2 == substr(n, 2) { print $1 }' SHA256SUMS)
[ -n "$want" ] || die "SHA256SUMS has no line for $IMG_NAME"
got=$(sha256sum "$IMG_NAME" | awk '{ print $1 }')
if [ "$got" != "$want" ]; then
  rm -f "$IMG_NAME"
  die "checksum mismatch for $IMG_NAME (want $want, got $got); the file was removed"
fi
echo "lifetime-vm: $IMG_NAME checksum verified"

# (2) Seed: a fresh ssh key made here, and the cloud-init documents.
cd "$WORK"
[ -f id_ed25519 ] || ssh-keygen -q -t ed25519 -N '' -C lifetime-vm -f id_ed25519
PUBKEY=$(cat id_ed25519.pub)

printf 'instance-id: lifetime-vm-1\nlocal-hostname: lifetime-vm\n' > seed/meta-data
: > seed/vendor-data

cat > seed/user-data <<EOF
#cloud-config
users:
  - name: probe
    shell: /bin/bash
    sudo: "ALL=(ALL) NOPASSWD:ALL"
    lock_passwd: true
    ssh_authorized_keys:
      - $PUBKEY
ssh_pwauth: false
package_update: true
packages: [git, ca-certificates, curl]
write_files:
  - path: /etc/profile.d/lifetime-probe.sh
    permissions: "0644"
    content: |
      export PATH="/usr/local/go/bin:\$HOME/.local/bin:\$HOME/go/bin:\$PATH"
  - path: /usr/local/sbin/lifetime-root.sh
    permissions: "0755"
    content: |
      #!/bin/sh
      set -eu
      cd /tmp
      curl -fsSL --proto '=https' -o go.tgz https://dl.google.com/go/go$GO_VERSION.linux-amd64.tar.gz
      curl -fsSL --proto '=https' -o go.tgz.sha256 https://dl.google.com/go/go$GO_VERSION.linux-amd64.tar.gz.sha256
      [ "\$(sha256sum go.tgz | awk '{print \$1}')" = "\$(tr -d ' \n' < go.tgz.sha256)" ]
      rm -rf /usr/local/go
      tar -C /usr/local -xzf go.tgz
      rm -f go.tgz go.tgz.sha256
      runuser -l probe -c 'sh -eu /usr/local/sbin/lifetime-user.sh'
  - path: /usr/local/sbin/lifetime-user.sh
    permissions: "0755"
    content: |
      set -eu
      cd "\$HOME"
      . /etc/profile.d/lifetime-probe.sh
      curl -fsSL --proto '=https' -o /tmp/claude-install.sh https://claude.ai/install.sh
      bash /tmp/claude-install.sh
      rm -f /tmp/claude-install.sh
      v=\$(claude --version | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1)
      [ "\$(printf '%s\n%s\n' "$CLAUDE_MIN" "\$v" | sort -V | head -n 1)" = "$CLAUDE_MIN" ] || { echo "Claude Code \$v is older than $CLAUDE_MIN" >&2; exit 1; }
      git clone --branch "$BRANCH" "$REPO_URL" niwa
      mkdir -p probe-parent
      cd niwa
      go vet -tags live ./internal/cli/
      go install ./cmd/niwa
      { go version; echo "claude \$v"; git rev-parse HEAD; } > "\$HOME/READY"
runcmd:
  - [sh, -c, "/usr/local/sbin/lifetime-root.sh > /var/log/lifetime-setup.log 2>&1 || touch /home/probe/FAILED"]
EOF

# Serve the seed on loopback only, for the boot; qemu's user network shows
# the host's 127.0.0.1 to the guest as 10.0.2.2.
python3 -m http.server "$SEED_PORT" --bind 127.0.0.1 --directory "$WORK/seed" > "$WORK/seed-server.log" 2>&1 &
SEED_PID=$!
trap 'kill "$SEED_PID" 2>/dev/null || true' EXIT INT TERM

# (3) Boot: a 30 GiB overlay on the verified image, under KVM.
[ -f disk.qcow2 ] || qemu-img create -q -f qcow2 -F qcow2 -b "$WORK/img/$IMG_NAME" disk.qcow2 30G
qemu-system-x86_64 \
  -enable-kvm -cpu host -smp 4 -m 8192 \
  -drive file="$WORK/disk.qcow2",if=virtio,format=qcow2 \
  -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$SSH_PORT-:22" \
  -smbios "type=1,serial=ds=nocloud;s=http://10.0.2.2:$SEED_PORT/" \
  -display none -serial "file:$WORK/serial.log" \
  -daemonize -pidfile "$WORK/qemu.pid"
echo "lifetime-vm: VM booting (pid $(cat "$WORK/qemu.pid")); boot log: $WORK/serial.log"

SSH="ssh -i $WORK/id_ed25519 -p $SSH_PORT -o UserKnownHostsFile=$WORK/known_hosts -o StrictHostKeyChecking=accept-new -o ConnectTimeout=5 -o BatchMode=yes probe@127.0.0.1"

# (4) Wait for cloud-init's setup, up to 30 minutes.
echo "lifetime-vm: waiting for the guest to install Go, Claude Code and the branch (up to 30 minutes)"
i=0
state=
while [ $i -lt 180 ]; do
  state=$($SSH 'if [ -f FAILED ]; then echo failed; elif [ -f READY ]; then echo ready; fi' 2>/dev/null || true)
  [ -z "$state" ] || break
  sleep 10
  i=$((i + 1))
done
case $state in
  ready) ;;
  failed) die "setup failed in the guest; read it with: $SSH sudo cat /var/log/lifetime-setup.log" ;;
  *) die "the guest wasn't ready after 30 minutes; see $WORK/serial.log, or try: $SSH" ;;
esac
$SSH cat READY

# (5) Next steps. The dialog-clear probe needs the switch on and the host
# armed first, and a fresh VM's observer record must be seeded before arm
# accepts it; the seed test refuses outside a VM.
PROBE="cd ~/niwa && NIWA_LIVE_DISPOSABLE=1 NIWA_LIVE_PROBE_PARENT=\$HOME/probe-parent go test -tags live -count=1 -timeout 40m -run $TEST -v ./internal/cli/"
if [ "$TEST" = TestDialogClearOnArmedHost ]; then
  PRE="3. Seed the VM's observer record, then turn the wake switch on and arm
   the host, typing the code each shows (the seeded record makes the arm
   meaningless in this VM, which is fine only because it's thrown away):
     cd ~/niwa && NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -run TestDialogClearSeedObserverRecord -v ./internal/cli/
     niwa wake on
     niwa observe arm --guard-reads-wake-record

4. Run the probe (about 15 minutes):"
  LAST=5
else
  PRE="3. Run the probe (about 22 minutes):"
  LAST=4
fi
cat <<EOF

lifetime-vm: the VM is ready. Left for you:

1. Reach the VM's console (an ssh shell):
     $SSH -t

2. Log Claude Code in, from the trusted parent directory, and accept the
   folder trust prompt when it asks; then quit Claude Code:
     cd ~/probe-parent && claude
   (inside it: /login, follow the link, then /exit)

$PRE
     $PROBE

$LAST. When done, stop the VM and remove everything:
     kill \$(cat $WORK/qemu.pid) && rm -rf $WORK
EOF
