# Domain Docs

How the engineering skills should consume this repo's domain documentation when exploring the codebase.

## Layout: single-context

This repo is **single-context**: one repository, one `GLOSSARY.md` at the root, and one `docs/adr/` directory for architecture decisions — shared by the whole repo. There is no `GLOSSARY-MAP.md` and there are no per-context `GLOSSARY.md` files.

`GLOSSARY.md` and `docs/adr/` are created on first use, not scaffolded up front: the `/domain-modeling` skill (reached via `/grill-with-docs` and `/improve-codebase-architecture`) writes them the first time a term or a decision is actually settled.

## Before exploring, read these

- **`GLOSSARY.md`** at the repo root.
- **`docs/adr/`**: read ADRs that touch the area you're about to work in.

If any of these files don't exist, **proceed silently**. Don't flag their absence; don't suggest creating them upfront.

## File structure

Single-context repo (this repo):

```
/
├── GLOSSARY.md
├── docs/
│   ├── adr/
│   │   ├── 0001-example-decision.md
│   │   └── 0002-example-decision.md
│   └── agents/
├── AGENTS.md
└── src/
```

Multi-context layout (root `GLOSSARY-MAP.md` plus per-context `GLOSSARY.md` under `src/<context>/`) is **not** used here; do not introduce it without the user asking for it.

## Use the glossary's vocabulary

When your output names a domain concept (in an issue title, a refactor proposal, a hypothesis, a test name), use the term as defined in `GLOSSARY.md`. Don't drift to synonyms the glossary explicitly avoids.

If the concept you need isn't in the glossary yet, that's a signal: either you're inventing language the project doesn't use (reconsider) or there's a real gap (note it for `/domain-modeling`).

## Flag ADR conflicts

If your output contradicts an existing ADR, surface it explicitly rather than silently overriding:

> _Contradicts ADR-0007 (event-sourced orders), but worth reopening because…_
