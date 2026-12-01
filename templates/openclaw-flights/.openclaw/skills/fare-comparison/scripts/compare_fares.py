#!/usr/bin/env python3
"""Normalize and rank flight quotes by total cost.

Reads a JSON array (or an object with a "quotes" array) and prints a ranked
Markdown table or JSON. Standard library only.
"""

from __future__ import annotations

import argparse
import json
import sys
from typing import NoReturn

FEE_FIELDS = ("base_fare", "taxes_fees", "bag_fees", "seat_fees", "other_fees")


def fail(message: str) -> NoReturn:
    sys.exit(message)


def load_quotes(path: str) -> list[dict]:
    try:
        with open(path, "r", encoding="utf-8") as f:
            data = json.load(f)
    except FileNotFoundError:
        fail(f"{path}: file not found")
    except json.JSONDecodeError as exc:
        fail(f"{path}: invalid JSON: {exc}")

    if isinstance(data, dict):
        data = data.get("quotes")
    if not isinstance(data, list):
        fail(f"{path}: expected a JSON array or an object with a 'quotes' array")

    quotes = []
    for index, raw in enumerate(data):
        if not isinstance(raw, dict):
            fail(f"{path}: quote #{index + 1} is not an object")
        quote = dict(raw)
        missing = [field for field in FEE_FIELDS if field not in quote]
        if missing:
            fail(
                f"{path}: quote #{index + 1} ({quote.get('source', 'unknown')}) "
                f"is missing: {', '.join(missing)}"
            )
        total = 0.0
        for field in FEE_FIELDS:
            try:
                total += float(quote[field] or 0)
            except (TypeError, ValueError):
                fail(f"{path}: quote #{index + 1} has a non-numeric {field}")
        quote["total"] = round(total, 2)
        quotes.append(quote)
    return quotes


def itinerary_key(quote: dict) -> tuple:
    return (
        str(quote.get("origin", "")).upper(),
        str(quote.get("destination", "")).upper(),
        str(quote.get("depart", "")),
        str(quote.get("return", "")),
        str(quote.get("cabin", "")).lower(),
    )


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Rank flight quotes by total cost")
    parser.add_argument("quotes", help="quotes JSON file")
    parser.add_argument("--cabin", default=None, help="only include this cabin")
    parser.add_argument("--max-stops", type=int, default=None, help="only include quotes with at most this many stops")
    parser.add_argument("--currency", default=None, help="only include this currency (required if the file mixes currencies)")
    parser.add_argument("--json", action="store_true", help="emit JSON instead of a Markdown table")
    args = parser.parse_args(argv)

    quotes = load_quotes(args.quotes)

    if args.cabin:
        wanted = args.cabin.lower()
        quotes = [q for q in quotes if str(q.get("cabin", "")).lower() == wanted]
    if args.max_stops is not None:
        quotes = [q for q in quotes if int(q.get("stops", 0)) <= args.max_stops]
    if args.currency:
        wanted = args.currency.upper()
        quotes = [q for q in quotes if str(q.get("currency", "")).upper() == wanted]

    if not quotes:
        fail("no quotes matched the filters")

    currencies = sorted({str(q.get("currency", "")).upper() for q in quotes})
    if len(currencies) > 1:
        fail(
            "quotes mix currencies ("
            + ", ".join(currencies)
            + "); filter with --currency or convert before comparing"
        )

    keys = {itinerary_key(q) for q in quotes}
    if len(keys) > 1:
        print(
            "warning: quotes describe different itineraries (dates/airports/cabin); "
            "ranking them may be misleading",
            file=sys.stderr,
        )

    missing_checks = [q for q in quotes if not q.get("checked_at")]
    if missing_checks:
        print(
            f"warning: {len(missing_checks)} quote(s) have no checked_at timestamp",
            file=sys.stderr,
        )

    quotes.sort(key=lambda q: q["total"])

    if args.json:
        print(json.dumps(quotes, indent=2, ensure_ascii=False))
        return 0

    currency = currencies[0]
    print("| # | Total | Headline | Airline | Route | Dates | Stops | Source | Checked |")
    print("|---|-------|----------|---------|-------|-------|-------|--------|---------|")
    for index, quote in enumerate(quotes, start=1):
        route = f"{quote.get('origin', '?')}→{quote.get('destination', '?')}"
        dates = f"{quote.get('depart', '?')} / {quote.get('return', '?')}"
        headline = quote.get("base_fare", 0)
        print(
            "| {index} | {currency} {total:,.2f} | {currency} {headline:,.2f} | {airline} | "
            "{route} | {dates} | {stops} | {source} | {checked} |".format(
                index=index,
                currency=currency,
                total=quote["total"],
                headline=float(headline or 0),
                airline=quote.get("airline", "?"),
                route=route,
                dates=dates,
                stops=quote.get("stops", "?"),
                source=quote.get("source", "?"),
                checked=quote.get("checked_at", "not recorded"),
            )
        )

    print()
    print("Totals include base fare, taxes/fees, bags, seats, and other fees as provided.")
    print("Assumptions and unknown fees live in each quote's notes; verify at the source before booking.")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
