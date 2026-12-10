# Repository Agent Instructions

## Git Commit Convention (Mandatory)

All agents (Antigravity, Codex, Claude Code, Cursor, etc.) making Git commits in this repository **MUST** follow the vendored **Conventional Commits v1.0.0** skill at:

- `.agents/skills/conventional-commits/SKILL.md`

### Required Commit Workflow

1. Inspect staged changes (`git diff --cached --stat` and `git diff --cached`) to confirm one atomic intent per commit. Split unrelated changes (e.g., dependency updates vs feature code vs docs/tooling) into separate commits.
2. Follow Conventional Commits v1.0.0 header format: `type(scope): concise English description` (or `type!: ...` / `BREAKING CHANGE:` footer for breaking changes).
   - Preferred types: `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`, `ci`, `style`, `chore`.
   - Preferred scopes: `model`, `store`, `middleware`, `handler`, `proxy`, `quota`, `ledger`, `breaker`, `deps`, `agent`.
3. Validate the exact commit message with the vendored validator **before** running `git commit`:
   ```bash
   PYTHONDONTWRITEBYTECODE=1 python3 .agents/skills/conventional-commits/scripts/conventional_commit.py '<commit-message>'
   ```
4. Never commit secrets, raw API keys, `.env` files, or unrelated unstaged edits.
