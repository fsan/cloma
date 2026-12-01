#!/usr/bin/env python3
"""Strip tracking and affiliate parameters from URLs.

Usage:
    python3 privacy_url.py URL [URL ...]
    printf '%s\n' "$url" | python3 privacy_url.py -
    python3 privacy_url.py --check URL

Exit codes:
    0  cleaned URL(s) printed
    2  --check found tracking parameters (or an invalid URL)
"""

from __future__ import annotations

import sys
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit

# Query parameters that identify a click, campaign, affiliate, or ad. Matching
# is case-insensitive; prefixes match any suffix.
_TRACKING_EXACT = {
    "gclid",
    "dclid",
    "fbclid",
    "msclkid",
    "yclid",
    "gbraid",
    "wbraid",
    "igshid",
    "twclid",
    "ttclid",
    "srsltid",
    "mc_eid",
    "mc_cid",
    "mkt_tok",
    "_ga",
    "_gl",
    "ref",
    "referrer",
    "referer",
    "affiliate",
    "aff",
    "affid",
    "aff_id",
    "partner",
    "campaign",
    "cmpid",
    "adgroup",
    "adid",
    "matchtype",
    "keyword",
    "creative",
    "device",
    "network",
    "src",
    "source",
}

_TRACKING_PREFIXES = (
    "utm_",
    "pk_",
    "mtm_",
    "sc_",
    "vero_",
    "hsa_",
    "oly_",
)


def is_tracking(name: str) -> bool:
    lowered = name.lower()
    if lowered in _TRACKING_EXACT:
        return True
    return any(lowered.startswith(prefix) for prefix in _TRACKING_PREFIXES)


def clean(url: str) -> tuple[str, list[str]]:
    parts = urlsplit(url.strip())
    if not parts.scheme or not parts.netloc:
        raise ValueError(f"not an absolute URL: {url!r}")

    kept = []
    removed = []
    for name, value in parse_qsl(parts.query, keep_blank_values=True):
        if is_tracking(name):
            removed.append(name)
        else:
            kept.append((name, value))

    cleaned = urlunsplit(
        (parts.scheme, parts.netloc, parts.path, urlencode(kept, doseq=True), parts.fragment)
    )
    return cleaned, removed


def main(argv: list[str]) -> int:
    check = False
    args = []
    for arg in argv:
        if arg == "--check":
            check = True
        else:
            args.append(arg)

    if not args or args == ["-"]:
        urls = [line.strip() for line in sys.stdin if line.strip()]
    else:
        urls = args

    if not urls:
        print("no URL given", file=sys.stderr)
        return 2

    found = False
    for url in urls:
        try:
            cleaned, removed = clean(url)
        except ValueError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2
        if removed:
            found = True
            print(f"removed: {', '.join(sorted(set(removed)))}", file=sys.stderr)
        print(cleaned)

    return 2 if check and found else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
