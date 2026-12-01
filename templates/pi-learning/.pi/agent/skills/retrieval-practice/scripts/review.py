#!/usr/bin/env python3
"""Minimal SM-2 style spaced-repetition deck.

Standard library only. The deck is a JSON object:

    {"version": 1, "cards": [ ... ]}

Each card records its scheduling state; this tool never touches anything
outside the deck file.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import tempfile
import uuid
from datetime import date, timedelta

DEFAULT_DECK = os.path.join("learning", "cards.json")


def today() -> date:
    return date.today()


def load_deck(path: str) -> dict:
    try:
        with open(path, "r", encoding="utf-8") as f:
            data = json.load(f)
    except FileNotFoundError:
        return {"version": 1, "cards": []}
    except json.JSONDecodeError as exc:
        sys.exit(f"{path}: invalid JSON: {exc}")
    if isinstance(data, list):
        data = {"version": 1, "cards": data}
    if not isinstance(data, dict):
        sys.exit(f"{path}: expected a JSON object with a 'cards' array")
    data.setdefault("version", 1)
    data.setdefault("cards", [])
    return data


def save_deck(path: str, data: dict) -> None:
    directory = os.path.dirname(path) or "."
    os.makedirs(directory, exist_ok=True)
    fd, tmp = tempfile.mkstemp(dir=directory, prefix=".cards-", suffix=".json")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(data, f, indent=2, ensure_ascii=False)
            f.write("\n")
        os.replace(tmp, path)
    except Exception:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def find_card(data: dict, card_id: str) -> dict:
    for card in data["cards"]:
        if card.get("id") == card_id:
            return card
    sys.exit(f"no card with id {card_id!r}")


def cmd_add(args: argparse.Namespace) -> None:
    data = load_deck(args.deck)
    front = args.front.strip()
    back = args.back.strip()
    if not front or not back:
        sys.exit("--front and --back must be non-empty")

    card = {
        "id": uuid.uuid4().hex[:8],
        "front": front,
        "back": back,
        "tags": list(dict.fromkeys(args.tag or [])),
        "created": today().isoformat(),
        "due": today().isoformat(),
        "interval": 0,
        "ease": 2.5,
        "reps": 0,
        "lapses": 0,
    }
    data["cards"].append(card)
    save_deck(args.deck, data)

    if args.json:
        print(json.dumps(card, indent=2))
    else:
        print(f"added {card['id']}: {front}")


def cmd_due(args: argparse.Namespace) -> None:
    data = load_deck(args.deck)
    now = today().isoformat()
    due = [c for c in data["cards"] if c.get("due", now) <= now]
    due.sort(key=lambda c: (c.get("due", ""), c.get("id", "")))
    if args.limit is not None:
        due = due[: args.limit]

    if args.json:
        print(json.dumps(due, indent=2, ensure_ascii=False))
        return
    if not due:
        print("No cards due.")
        return
    for card in due:
        tags = f" [{', '.join(card.get('tags', []))}]" if card.get("tags") else ""
        print(f"{card['id']} (due {card.get('due', now)}){tags}")
        print(f"  Q: {card['front']}")
        print(f"  A: {card['back']}")


def cmd_grade(args: argparse.Namespace) -> None:
    if not 0 <= args.quality <= 5:
        sys.exit("--quality must be between 0 and 5")

    data = load_deck(args.deck)
    card = find_card(data, args.id)
    quality = args.quality

    if quality < 3:
        card["reps"] = 0
        card["interval"] = 1
        card["lapses"] = int(card.get("lapses", 0)) + 1
    else:
        reps = int(card.get("reps", 0))
        if reps == 0:
            interval = 1
        elif reps == 1:
            interval = 6
        else:
            interval = max(1, round(int(card.get("interval", 1)) * float(card.get("ease", 2.5))))
        card["interval"] = interval
        card["reps"] = reps + 1

    # SM-2 ease update, clamped so cards never become impossible or trivial.
    ease = float(card.get("ease", 2.5))
    ease += 0.1 - (5 - quality) * (0.08 + (5 - quality) * 0.02)
    card["ease"] = round(max(1.3, ease), 3)

    card["last_grade"] = quality
    card["last_reviewed"] = today().isoformat()
    card["due"] = (today() + timedelta(days=int(card["interval"]))).isoformat()

    save_deck(args.deck, data)

    if args.json:
        print(json.dumps(card, indent=2, ensure_ascii=False))
    else:
        print(
            f"{card['id']}: next review {card['due']} "
            f"(interval {card['interval']}d, ease {card['ease']})"
        )


def cmd_stats(args: argparse.Namespace) -> None:
    data = load_deck(args.deck)
    now = today().isoformat()
    cards = data["cards"]
    due = sum(1 for c in cards if c.get("due", now) <= now)
    new = sum(1 for c in cards if not c.get("last_reviewed"))
    leeches = sum(1 for c in cards if int(c.get("lapses", 0)) >= 3)

    if args.json:
        print(json.dumps(
            {"total": len(cards), "due": due, "new": new, "leeches": leeches},
            indent=2,
        ))
        return
    print(f"deck: {args.deck}")
    print(f"cards: {len(cards)}  due: {due}  new: {new}  leeches: {leeches}")


def add_deck_arg(parser: argparse.ArgumentParser) -> None:
    parser.add_argument(
        "--deck",
        default=DEFAULT_DECK,
        help=f"deck path (default: {DEFAULT_DECK})",
    )


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Spaced-repetition deck manager")
    sub = parser.add_subparsers(dest="command", required=True)

    add = sub.add_parser("add", help="add a card")
    add_deck_arg(add)
    add.add_argument("--front", required=True)
    add.add_argument("--back", required=True)
    add.add_argument("--tag", action="append", default=[])
    add.add_argument("--json", action="store_true")
    add.set_defaults(func=cmd_add)

    due = sub.add_parser("due", help="show cards due today")
    add_deck_arg(due)
    due.add_argument("--limit", type=int, default=None)
    due.add_argument("--json", action="store_true")
    due.set_defaults(func=cmd_due)

    grade = sub.add_parser("grade", help="grade a card (0-5)")
    add_deck_arg(grade)
    grade.add_argument("--id", required=True)
    grade.add_argument("--quality", type=int, required=True)
    grade.add_argument("--json", action="store_true")
    grade.set_defaults(func=cmd_grade)

    stats = sub.add_parser("stats", help="show deck statistics")
    add_deck_arg(stats)
    stats.add_argument("--json", action="store_true")
    stats.set_defaults(func=cmd_stats)

    return parser


def main() -> None:
    parser = build_parser()
    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
