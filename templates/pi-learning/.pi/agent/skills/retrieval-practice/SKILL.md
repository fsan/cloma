---
name: retrieval-practice
description: Turn study material into spaced-repetition cards, run due reviews, and grade recall with an SM-2-style scheduler. Use when the user wants to remember what they learned, review a topic later, or build a flashcard deck.
---

# Retrieval practice

Memory is built by retrieving, not rereading. Keep a small deck of cards and
review it on a schedule.

## Deck file

The default deck is `learning/cards.json` in the workspace. Keep one deck per
goal unless the user asks otherwise. Never delete cards without asking.

## Running the tool

The helper is `scripts/review.py` next to this `SKILL.md`. Run it from the
workspace (so the default `learning/cards.json` resolves there), using the
script's path relative to this skill directory. Do not `cd` into the skill
directory, or the deck will be created inside it.

```bash
# Add a card
python3 scripts/review.py add \
  --front "Why does a B-tree stay shallow?" \
  --back "High fanout: each node holds many keys, so height grows logarithmically." \
  --tag databases

# Show cards due today
python3 scripts/review.py due --limit 10

# Grade recall: 0 = blank, 3 = correct with effort, 5 = instant
python3 scripts/review.py grade --id a1b2c3d4 --quality 4

# Deck status
python3 scripts/review.py stats
```

Add `--json` for machine-readable output and `--deck <path>` to use another
deck. The script uses only the Python standard library and writes atomically.

## Writing good cards

- One idea per card. Split compound cards.
- Ask for production: "derive", "explain why", "what happens if".
- The back should be short enough to check in a few seconds.
- Add a concrete example when the idea is abstract.
- Do not memorize wording you do not understand; make a card for the gap
  instead.
- Prefer 5–15 new cards per session. A huge deck is a procrastination method.

## Session flow

1. Run `due` and review the returned cards one at a time.
2. Show the front, wait for the user's answer, then show the back.
3. Grade honestly. `2` or below means the card returns tomorrow.
4. For every failure, write down the missing prerequisite in
   `learning/<topic>/QUESTIONS.md` and consider a smaller card.
5. End with `stats` so the user sees what is scheduled.

## Grading scale

| Quality | Meaning |
|---------|---------|
| 0 | Blank; no memory of the idea |
| 1 | Wrong, but recognized it afterward |
| 2 | Wrong with a partial piece |
| 3 | Correct, but slow or with a hint |
| 4 | Correct and comfortable |
| 5 | Instant and confident |

A grade below 3 resets the card's streak; a leech (many lapses) should be
rewritten, not drilled harder.
