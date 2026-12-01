---
name: source-evaluation
description: Judge whether a source is credible and appropriate for learning, separate primary evidence from summary, and record why. Use when reading papers, articles, documentation, videos, or any material the user wants to learn from.
---

# Source evaluation

Not every confident explanation deserves to become a belief. Evaluate before
you build knowledge on it.

## Checklist

1. **Type.** Is this a primary source (dataset, paper, spec, source code,
   original document), a secondary summary, or an opinion? Record the type.
2. **Author and venue.** Who wrote it, and what incentive do they have? Check
   for expertise, affiliation, and conflicts of interest.
3. **Evidence.** Does it show data, a derivation, a reproducible experiment, or
   only assertions? Prefer claims that could be checked.
4. **Recency.** When was it published or last updated? For fast-moving fields,
   stale material is a trap. Note the date.
5. **Corroboration.** Do independent sources agree? If they disagree, find out
   whether they are measuring the same thing.
6. **Specificity.** Vague claims that cannot be falsified are weak. Look for
   definitions, scope conditions, and limitations.
7. **Reproducibility.** Could you follow the steps or re-run the analysis? If
   not, treat the claim as provisional.

## Output

Append to `learning/<topic>/sources.md`:

```markdown
## <Title>
- URL:
- Author / venue:
- Date:
- Type: primary | secondary | opinion
- Why credible:
- Caveats / conflicts:
- Claims used:
- Checked against:
```

Add a one-line verdict: `primary source, use it`, `useful summary, verify the
claims`, or `do not rely on this`.

## Epistemic labels

When explaining, label claims:

- **Evidence:** supported by a primary source or a reproducible check.
- **Consensus:** widely agreed, with citations.
- **Model:** a useful simplification that is not literally true.
- **Speculation:** your inference; say so and propose how to test it.

Never present speculation as evidence.

## Rules

- Never invent a citation, DOI, author, or date. If you cannot verify a source,
  say the source is unverified.
- Prefer one strong primary source over five summaries of it.
- When sources conflict, report the conflict and the strongest evidence on each
  side instead of averaging them into false confidence.
