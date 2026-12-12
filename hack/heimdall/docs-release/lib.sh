# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Sourced by the recorded scripts. run prints a command with a prompt and then
# runs it in the same shell, so a recording shows what was typed and printed.
export PATH=$HOME/bin:$PATH
run() {
  printf '\033[1;32m$\033[0m %s\n' "$*"
  eval "$*"
}
pause() { sleep "${1:-2}"; }
