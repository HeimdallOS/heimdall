# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Sourced by the recorded scripts. run prints a command with a shell prompt
# and then runs it, so the recording reads like a terminal session.
export PATH=$HOME/bin:$PATH
run() {
  printf '\033[1;33m$\033[0m %s\n' "$*"
  timeout --foreground 20m bash -o pipefail -c "$*"
  local rc=$?
  [ $rc -ne 0 ] && printf '\033[2m(exit status %d)\033[0m\n' "$rc"
  return 0
}
