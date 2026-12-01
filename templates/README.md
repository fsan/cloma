# Example cloma templates

These directories are ready-to-import cloma templates.

```bash
cloma template import ./templates/pi-learning --name pi-learning
cloma template import ./templates/openclaw-flights --name openclaw-flights
```

Then use one:

```bash
cloma --agent pi --template pi-learning
cloma --agent openclaw --template openclaw-flights
```

Each template's contents mirror the agent user's home inside the sandbox
(`/home/agent`). See the **Templates** section of the top-level README for the
format, lifecycle, and export workflow.

| Template | Agent | What it adds |
|----------|-------|--------------|
| `pi-learning` | `pi` | Learning-focused instructions, five skills, and a stdlib spaced-repetition tool |
| `openclaw-flights` | `openclaw` | Privacy-conscious flight-price research skills, neutral-URL and fare-comparison scripts, and workspace instructions |

Notes:

- `openclaw-flights` deliberately does **not** include `.openclaw/openclaw.json`:
  cloma generates that file at launch with the Ollama relay, gateway token,
  browser path, and tool configuration. A template copy would override them.
- OpenClaw skills are installed under `~/.openclaw/skills`, so they load
  regardless of the workspace directory the agent runs in.
- Both templates are payload-only (no setup hooks); every file they ship is
  plain text or a Python stdlib script.
