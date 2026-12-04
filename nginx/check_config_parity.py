#!/usr/bin/env python3
"""Fail if nginx.conf (deployed) and nginx.local.conf (local) drift apart.

The two files are maintained by hand. In April the /auth/ proxy buffers were
added to the local file only, so Google sign-in returned 502 on staging while
working locally. This check compares the settings that affect behaviour behind
the proxy, in every location both files define, plus the top-level gzip and
upstream settings:

    proxy_*, gzip*, keepalive, limit_req*, server (inside upstream blocks)

Server-level differences (listen, ssl_*, server_name, redirects) are expected
and ignored. Run from anywhere: python3 nginx/check_config_parity.py
"""
import collections
import pathlib
import re
import sys

HERE = pathlib.Path(__file__).resolve().parent
DEPLOYED = HERE / "nginx.conf"
LOCAL = HERE / "nginx.local.conf"
COMPARED = re.compile(r"^(proxy_\w+|gzip\w*|keepalive|limit_req\w*|server)\b")


def scopes(path: pathlib.Path) -> dict[str, collections.Counter]:
    """Map each scope ("top", "upstream <name>", "location <match>") to the
    compared directives it contains, normalised for whitespace."""
    found: dict[str, collections.Counter] = collections.defaultdict(collections.Counter)
    stack: list[str] = []
    for raw in path.read_text().splitlines():
        line = raw.split("#", 1)[0].strip()
        if not line:
            continue
        opened = re.match(r"^(location|upstream)\s+(.+?)\s*\{$", line)
        if opened:
            stack.append(f"{opened.group(1)} {' '.join(opened.group(2).split())}")
            continue
        if line.endswith("{"):
            stack.append("")  # server, *_by_lua_block, map, ...: not compared by name
            continue
        if line == "}":
            if stack:
                stack.pop()
            continue
        named = [s for s in stack if s]
        scope = named[-1] if named else ("top" if not stack else None)
        if scope is None:  # directly inside server {} or another unnamed block
            continue
        directive = " ".join(line.rstrip(";").split())
        if COMPARED.match(directive) and not (scope == "top" and directive.startswith("server")):
            found[scope][directive] += 1
    return found


def main() -> int:
    deployed, local = scopes(DEPLOYED), scopes(LOCAL)
    problems = []
    for scope in sorted(set(deployed) & set(local) | {"top"}):
        only_deployed = deployed[scope] - local[scope]
        only_local = local[scope] - deployed[scope]
        for d in sorted(only_deployed):
            problems.append(f"{scope}: '{d}' is only in nginx.conf")
        for d in sorted(only_local):
            problems.append(f"{scope}: '{d}' is only in nginx.local.conf")
    for scope in sorted(set(deployed) ^ set(local)):
        if scope.startswith("upstream"):
            where = "nginx.conf" if scope in deployed else "nginx.local.conf"
            problems.append(f"{scope}: defined only in {where}")
    if problems:
        print("nginx configs have drifted apart. Apply the same change to both files:")
        for p in problems:
            print("  - " + p)
        return 1
    shared = len(set(deployed) & set(local))
    print(f"nginx configs agree on proxy/gzip/keepalive/rate-limit settings ({shared} shared scopes checked).")
    return 0


if __name__ == "__main__":
    sys.exit(main())
