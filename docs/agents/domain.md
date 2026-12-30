# Domain Docs

How the engineering skills should consume this repo's domain documentation when exploring the codebase. The skills name default paths; this repo uses others:

| Skills say | Here |
| --- | --- |
| `GLOSSARY.md` | `docs/GLOSSARY.md` |
| `docs/adr/` | `docs/ARCHITECTURE.md`, which holds the decisions and residual risks |

There is one context, so there is no `GLOSSARY-MAP.md`. Don't create the default paths: `docs/*.md` ships in the binary (`shizo docs`), and a second glossary would drift from it.

## Before exploring, read these

- **`docs/GLOSSARY.md`**
- **`docs/ARCHITECTURE.md`**: the parts that touch the area you're about to work in.

## Use the glossary's vocabulary

When your output names a domain concept (in an issue title, a refactor proposal, a hypothesis, a test name), use the term as defined in `docs/GLOSSARY.md`. Don't drift to synonyms the glossary explicitly avoids.

If the concept you need isn't in the glossary yet, that's a signal: either you're inventing language the project doesn't use (reconsider) or there's a real gap (note it for `/domain-modeling`).

## Flag conflicts with decisions

If your output contradicts a decision in `docs/ARCHITECTURE.md`, surface it explicitly rather than silently overriding it. A changed decision is recorded there, in the same change.
