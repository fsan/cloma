---
name: flight-price-research
description: Research and compare flight prices with fresh browser sessions, no logins, neutral URLs, and normalized total costs. Use whenever the user asks what a flight costs, wants fare options, or wants to check whether a price is good.
---

# Flight price research

Produce a defensible comparison of fares, not a screenshot of one search.

## 1. Clarify the search

Ask only what is missing, then restate it:

- Origin and destination airports (codes), and whether nearby airports count.
- Dates, or a range with how much flexibility is allowed.
- Passengers (adults/children/infants), cabin, and currency.
- Checked bags, carry-on constraints, seat selection, and whether the user
  cares about total cost or headline fare.
- Maximum stops, overnight layovers, and self-transfer tolerance.

If the user says "cheapest", define it: lowest total for a comparable itinerary,
including bags and seats. A lower headline fare with a paid bag may lose.

## 2. Set up a neutral session

For **each source**, start a fresh browser session/context:

1. Do not reuse a logged-in profile. Do not sign in anywhere.
2. Clear cookies and site storage before loading, and close the context when
   done. Prefer the browser tool's incognito/private mode if it exposes one.
3. Deny geolocation and notifications. Decline optional marketing cookies;
   choose "necessary only" when offered.
4. Do not accept saved searches, price alerts, newsletters, or app installs.
5. Use the site's neutral entry page, not an affiliate or ad link.
6. Strip tracking and affiliate parameters from URLs with the helper:

```bash
python3 {baseDir}/scripts/privacy_url.py "<url>"
```

7. Space requests out. Load a handful of pages per site per search, not dozens.

The full checklist is in the `privacy-research-hygiene` skill.

### What this neutralizes — and what it does not

Cookies, localStorage, logged-in state, loyalty status, saved payment methods,
search history, and affiliate/referral parameters are the signals you can
remove. **IP address, device fingerprint, and real-time revenue management are
not fully controllable from the sandbox.** Do not claim the price is
"unpersonalized"; say that the session was isolated and that some variance is
outside your control. Do not use VPNs or spoofing to evade a site's policies.

## 3. Collect from independent sources

Use at least three, and keep the itinerary parameters identical:

| Tier | Source | Why |
|------|--------|-----|
| Baseline | Airline direct site | Authoritative fare, rules, and availability |
| Neutral | ITA Matrix (Google) | No booking flow, useful base-fare sanity check |
| Aggregator | Google Flights, Kayak, Skyscanner, Momondo | Coverage and price spread |
| Cross-check | Online travel agency | Only to confirm availability; note support/bundle risk |

For each quote record:

- Source and exact URL (after stripping tracking).
- Airline, flight numbers, operating carrier.
- Origin/destination, departure/arrival times, stops, layover duration.
- Cabin, fare brand, refundability/change rules.
- Headline fare, taxes/fees, checked-bag fee, seat fee, other fees.
- Currency and the time you checked it.

If a page shows "from" prices without a bookable itinerary, label it as a
teaser and do not treat it as a quote.

## 4. Normalize the total

Use the `fare-comparison` skill and its script to rank quotes on a comparable
total:

```
total = headline fare + taxes/fees + checked bags + seats + other mandatory fees
```

Assumptions must be explicit. If the user has no checked bag, do not add one to
one quote and not another. If the fare is basic economy, note what it excludes.

Also compare non-price dimensions: total travel time, number of stops, airport
transfers, overnight layovers, self-transfer risk, and change/refund rules.

## 5. Report

Lead with the answer. Use a compact ranked table, then caveats:

```markdown
## Options (checked <date/time UTC>)

| # | Total | Airline | Route | Dates | Stops | Source | Notes |
|---|-------|---------|-------|-------|-------|--------|-------|
| 1 | $612 | ... | JFK→LHR | ... | 0 | Airline direct | 1 bag included |
| 2 | $648 | ... | ... | ... | 1 | ITA Matrix | +$70 bag |

**Cheapest total:** ...
**Cheapest headline fare:** ... (but +$X bag makes it $Y)
**Best trade-off:** ...

### Assumptions
- ...

### Sources and checks
- <URL> — checked <timestamp>
- ...

### What to recheck before booking
- ...
```

Never claim a fare will still be available. Prices change; the report is a
snapshot.

## 6. Guardrails

- **No booking.** Never proceed past the itinerary selection into passenger or
  payment details. Never place a hold.
- **No accounts.** No airline, loyalty, metasearch, or Google sign-in.
- **No PII.** Do not enter names, passports, dates of birth, or payment data
  into any site.
- **No evasion.** Do not solve or bypass CAPTCHAs, bot checks, or rate limits.
  If blocked, switch sources and say which one was inaccessible.
- **No scraping behind a login** and no bulk crawling. Use one search at a time.
- **No fabricated quotes.** If you cannot load a source, say so and continue
  with the sources you could load.
