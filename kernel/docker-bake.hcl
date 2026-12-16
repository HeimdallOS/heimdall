# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
variable "SOURCE_DATE_EPOCH" { default = "0" }
variable "MODULE_CERT_SHA256" { default = "" }
variable "KERNEL_KEY_FILE" { default = "" }
target "prepared" {
  context = "upstream"
  dockerfile = "Pkgfile"
  target = "kernel-prepare"
  args = { SOURCE_DATE_EPOCH = SOURCE_DATE_EPOCH }
}
target "kernel" {
  context = "."
  dockerfile = "Dockerfile"
  target = "kernel"
  contexts = { prepared = "target:prepared" }
  args = {
    SOURCE_DATE_EPOCH = SOURCE_DATE_EPOCH
    MODULE_CERT_SHA256 = MODULE_CERT_SHA256
  }
  secret = ["id=kernel_key,src=${KERNEL_KEY_FILE}"]
}
target "sdk" {
  inherits = ["kernel"]
  target = "sdk"
}
target "extension" {
  context = "extension"
  dockerfile = "Dockerfile"
  contexts = { sdk = "target:sdk" }
  args = { MODULE_CERT_SHA256 = MODULE_CERT_SHA256 }
  secret = ["id=kernel_key,src=${KERNEL_KEY_FILE}"]
}
target "boot-test" {
  inherits = ["kernel"]
  target = "boot-test"
}
