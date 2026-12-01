---
name: fare-comparison
description: Normalize flight quotes into comparable total costs, rank them, and flag non-equivalent itineraries. Use after collecting fares, or when the user asks which of several options is actually cheapest.
---

# Fare comparison

A headline fare is not a total cost. This skill makes quotes comparable before
you rank them.

## Quote file

Collect quotes in a JSON array (or an object with a `quotes` array). Use
`quotes.example.json` next to this `SKILL.md` as the schema:

```json
[
  {
    "source": "Airline direct",
    "url": "https://...",
    "airline": "BA",
    "flight_numbers": "BA178",
    "origin": "JFK",
    "destination": "LHR",
    "depart": "2026-05-01",
    "return": "2026-05-08",
    "stops": 0,
    "cabin": "economy",
    "currency": "USD",
    "base_fare": 420,
    "taxes_fees": 180,
    "bag_fees": 65,
    "seat_fees": 0,
    "other_fees": 0,
    "checked_at": "2026-04-20T10:00:00Z",
    "notes": "1 checked bag included"
  }
]
```

`total = base_fare + taxes_fees + bag_fees + seat_fees + other_fees`.

If a fee is unknown, put `0` and say so in `notes`; do not silently assume it
is free. Use the same bag/seat assumptions for every quote.

## Run the tool

```bash
python3 {baseDir}/scripts/compare_fares.py quotes.json
python3 {baseDir}/scripts/compare_fares.py quotes.json --cabin economy --max-stops 1
python3 {baseDir}/scripts/compare_fares.py quotes.json --json
```

The script refuses to mix currencies unless you filter with `--currency`. It
also warns when quotes do not describe the same itinerary (different dates,
airports, or cabin), because ranking those is misleading.

## Reading the result

- Rank by **total**, not headline fare.
- Keep the headline fare visible so the user can see why the ranking changed.
- Treat a suspiciously low fare as suspect: check fare brand, baggage, seat
  selection, connection time, self-transfer, and whether the price is a teaser.
- If two options are within a few percent, say they are effectively tied and
  compare schedule, stops, and fare rules instead.
- Never imply the price is guaranteed. Note the check timestamp.

## Reporting additions

For each ranked option, add:

- What is included (bags, seat, meal, refundability).
- What is excluded or assumed.
- Any operational risk (short connection, self-transfer, separate tickets,
  overnight airport stay).
- The source URL and check time.
