#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Makes the tree that is published and tested: a copy of the repository whose
# application uses the images that belong to it.
#
#   stage.sh <directory>
#
# NODE_IMAGE and PROVISIONER_IMAGE are those images. A release passes them with
# their digests; without them the images named in the chart stay.
set -euo pipefail

out="${1:?say where the copy goes}"
tools="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

[ ! -e "${out}/heimdallos" ] || { echo "${out}/heimdallos exists already" >&2; exit 1; }
mkdir -p "${out}"
cp -RL "${tools}/../repos/heimdallos" "${out}/heimdallos"
python3 - "${out}/heimdallos/packages/apps/heimdallos" <<'PY'
import json
import os
import pathlib
import re
import sys

app = pathlib.Path(sys.argv[1])
values, schema = app / "values.yaml", app / "values.schema.json"
for key, variable in (("image", "NODE_IMAGE"), ("provisionerImage", "PROVISIONER_IMAGE")):
    image = os.environ.get(variable)
    if not image:
        continue
    text, n = re.subn(rf"(?m)^({key}: ).*$", lambda m: m.group(1) + image, values.read_text(encoding="utf-8"))
    if n != 1:
        sys.exit(f"{values}: found {n} times {key}, expected one")
    values.write_text(text, encoding="utf-8")
    described = json.loads(schema.read_text(encoding="utf-8"))
    described["properties"][key]["default"] = image
    schema.write_text(json.dumps(described, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
PY
# The catalog entry carries the schema.
python3 "${tools}/gen-appdefs.py" "${out}/heimdallos/packages/system/heimdallos-rd" >/dev/null
echo "${out}/heimdallos"
