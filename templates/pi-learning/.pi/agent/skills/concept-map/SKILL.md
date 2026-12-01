---
name: concept-map
description: Build a mental model of a topic as a concept map, test it with predictions and edge cases, and expose prerequisite gaps. Use when a topic feels like a pile of disconnected facts or the user asks how ideas fit together.
---

# Concept map

A concept map is a test of understanding, not a decorative diagram. Every edge
must be a relationship you can state and defend.

## Procedure

1. **List the concepts.** Name the entities, quantities, processes, and rules
   in the topic. Keep each node to a short noun phrase.
2. **State relationships.** Add directed edges with a verb: *causes*,
   *constrains*, *is an instance of*, *is proportional to*, *must precede*.
   Vague edges like "relates to" are not allowed.
3. **Find prerequisites.** Mark nodes the user does not understand yet. Those
   are the real next topics.
4. **Predict.** For each important edge, derive a prediction: what changes if
   the parent node changes? What breaks if the edge is removed?
5. **Test with edge cases.** Find a case where the map predicts the wrong
   thing; repair the map.
6. **Explain it flat.** Write a Feynman-style explanation in plain language
   without jargon. If it needs jargon, an edge is missing.

## Output

Write `learning/<topic>/MAP.md`:

```markdown
# <Topic> concept map

## Nodes
- <concept>: <one-line definition>

## Edges
- <A> --causes--> <B>: <why>

## Prerequisites
- <concept>: known | shaky | missing

## Predictions
- If <X> increases, <Y> ... because ...

## Edge cases
- <case>: <what the map predicts> / <what actually happens>

## Plain-language explanation
<no jargon, one paragraph>
```

## Rules

- A node with no edges is not understood yet; find its relationships or remove
  it.
- Prefer a small map with defended edges over a large map with labels.
- When the map becomes too big, split it along a prerequisite boundary and
  learn the pieces in order.
- Update the map after every session; do not let it become a stale artifact.
