---
name: privacy-research-hygiene
description: Run web research in isolated browser sessions with no logins, cleared storage, stripped tracking parameters, and no personalization signals. Use before price research, comparison shopping, or any task where being tracked would distort results.
---

# Privacy research hygiene

Being identified changes what you are shown. Isolate each research session and
remove the signals you control.

## Per-source recipe

For every site you query:

1. **Fresh context.** Open a new browser session/context (private/incognito if
   available). Do not reuse a profile that has visited the site before.
2. **No identity.** Do not sign in. Do not connect a Google/Apple/social
   account. Do not use loyalty numbers or saved payment methods.
3. **Clear state.** Start with empty cookies and site storage. If the tool
   exposes cookies/storage commands, clear them before the first navigation.
4. **Deny permissions.** Reject geolocation, notifications, clipboard, and
   camera/microphone prompts.
5. **Minimize consent.** Decline optional/marketing cookies. Choose "necessary
   only" when offered. If the site only allows "accept all", accept, keep the
   session isolated, and close the context afterward.
6. **Neutral URL.** Enter through the site's normal search page. Strip tracking
   and affiliate parameters first:

```bash
python3 {baseDir}/../flight-price-research/scripts/privacy_url.py "<url>"
```

7. **No helpers.** Dismiss newsletter popups, app-install banners, price alerts,
   and saved-search offers. Do not opt in.
8. **Close.** End the context after collecting the data, so nothing carries to
   the next search.

## What distorts results

| Signal | What to do |
|--------|------------|
| Logged-in account / loyalty status | Never sign in |
| Cookies and localStorage | Fresh context, clear state |
| Search history on the site | New context; avoid repeating the same query in one session |
| Referral/affiliate/campaign parameters | Strip with `privacy_url.py` |
| Geolocation | Deny the permission; use the site's manual airport entry |
| Currency/locale | Use one explicit currency and locale for all sources |
| Device fingerprint | Keep the browser defaults; do not install odd extensions |
| IP address / real-time pricing | Not controllable here; compare multiple sources and a neutral baseline |

## Limits and honesty

- You can neutralize client-side signals, not the site's own pricing model.
- Never claim a price is "unbiased", "unpersonalized", or "the real price".
  Say the session was isolated and report the spread across sources instead.
- Do not use VPNs, proxies, forged identities, or fingerprint spoofing to evade
  a site's rules. If access is blocked, use another source.
- Do not solve CAPTCHAs, rotate identities to dodge rate limits, or crawl the
  site. One considered search at a time.

## Quick verification

Before trusting a session, check:

- The page does not show an account name or "welcome back".
- The cart/hold is empty.
- No saved itinerary or recent search is pre-filled.
- The currency selector matches the one you will report.
- The URL has no `utm_`, `gclid`, `fbclid`, `ref`, or affiliate parameters.
