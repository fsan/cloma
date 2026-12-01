---
name: learning-plan
description: Build a diagnosis-first learning plan for a new topic, including checkpoints, a schedule, and concrete evidence of mastery. Use when the user says they want to learn, understand, or get good at something.
---

# Learning plan

Turn "I want to learn X" into a small plan that can be executed in sessions.

## Procedure

1. **Clarify the outcome.** Ask what the user wants to be able to *do* after
   learning this. Prefer a concrete performance ("explain how B-trees keep
   height logarithmic", "ship a working parser") over "understand X".
2. **Diagnose the starting point.** Ask 2–3 short questions that reveal the
   prerequisites. Do not ask more than one at a time. If the user cannot answer,
   that is useful data, not a failure.
3. **Name the gap.** List the ideas the outcome depends on and mark each as
   `known`, `shaky`, or `missing` based on the diagnosis.
4. **Choose a spine.** Pick one primary source (book chapter, paper, course,
   documentation) and at most two supporting sources. Avoid collecting ten
   resources instead of starting.
5. **Write checkpoints.** Each checkpoint must have a test the user can pass
   without notes: recall, derivation, or a small application.
6. **Schedule.** Estimate 2–6 sessions. For each, give a goal, a practice task,
   and a retrieval review of earlier material.
7. **Define evidence.** State what would convince you the topic is learned, and
   what would remain untested.

## Output

Write `learning/<topic-slug>/PLAN.md` in the workspace:

```markdown
# <Topic>

## Outcome
## Current level (diagnosis)
## Concepts and status
## Spine sources
## Sessions
| Session | Goal | Practice | Retrieval |
## Evidence of mastery
## Known unknowns
```

Keep it under one page. Update it as the diagnosis changes; do not pretend the
first plan was right.

## Rules

- Do not design a plan from zero knowledge of the user. Diagnose first.
- If the outcome is too large, cut it into a first milestone and say what was
  deferred.
- If the user's prerequisite gap is large, say so plainly and propose the
  smaller prerequisite topic.
