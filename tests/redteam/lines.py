#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Reads tests/redteam/lines.yaml for shell scripts and the workflow.

  lines.py names           prints the names of all lines, one per line
  lines.py matrix          prints the names as a JSON list, for a job matrix
  lines.py env <name>      prints the fields of one line as shell assignments
"""

import json
import pathlib
import shlex
import sys



def load(path: pathlib.Path) -> list:
    """Parses lines.yaml: a list of flat mappings under "lines:". The parser
    covers only that shape, so the script needs no YAML library on runners
    that lack one."""
    lines, current = [], None
    for raw in path.read_text().splitlines():
        text = raw.split(" #", 1)[0].rstrip() if not raw.lstrip().startswith("#") else ""
        if not text.strip() or text.strip() == "lines:":
            continue
        item = text.strip()
        if item.startswith("- "):
            current = {}
            lines.append(current)
            item = item[2:]
        if current is None or ":" not in item:
            raise SystemExit(f"lines.py: cannot read this line of {path.name}: {raw}")
        key, value = (part.strip() for part in item.split(":", 1))
        if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
            value = value[1:-1]
        elif value in ("true", "false"):
            value = value == "true"
        current[key] = value
    return lines


LINES = load(pathlib.Path(__file__).parent / "lines.yaml")


def main():
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    command = sys.argv[1]
    if command == "names":
        print("\n".join(l["name"] for l in LINES))
    elif command == "matrix":
        print(json.dumps([l["name"] for l in LINES]))
    elif command == "env" and len(sys.argv) == 3:
        match = [l for l in LINES if l["name"] == sys.argv[2]]
        if not match:
            sys.exit(f"lines.py: no line named {sys.argv[2]} in lines.yaml")
        for key, value in match[0].items():
            if isinstance(value, bool):
                value = "true" if value else "false"
            print(f"LINE_{key.upper()}={shlex.quote(str(value))}")
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
