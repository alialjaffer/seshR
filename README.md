<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/dark.png">
    <img src="docs/logo/light.png" alt="seshR" width="660">
  </picture>
</h1>

[![CI](https://github.com/alialjaffer/seshr/actions/workflows/ci.yml/badge.svg?branch=main&event=push)](https://github.com/alialjaffer/seshr/actions/workflows/ci.yml)

Lists your Claude Code, OpenCode, Command Code, and Pi sessions with their directories. Resume any of them from any directory.

I lose all my terminal tabs when Ghostty crashes. This tells me what was open.


![Find the sessions a crash closed](docs/screenshots/overview.webp)

*The picture uses made-up data.*

## Install

Requires macOS or Linux.

**Homebrew:**

```sh
brew install alialjaffer/tap/seshr
```

**Prebuilt binary** from [Releases](https://github.com/alialjaffer/seshr/releases), for macOS and Linux (amd64 and arm64). Verify with `checksums.txt`.

**From source** (needs Go):

```sh
git clone https://github.com/alialjaffer/seshr.git
cd seshr
make install
```

`make install` builds the binary and links it to `~/.local/bin/seshr`.

Homebrew installs bash and zsh completion. `make install` links them under `~/.local/share`. zsh also needs `~/.local/share/zsh/site-functions` in `fpath`.

## Upgrade

```sh
seshr upgrade
```

Homebrew installs run `brew upgrade`. Other installs download the latest release binary and check its checksum. From a source clone, run `make upgrade`.

## Use

List sessions, newest first:

```sh
seshr
```

```
 1  claude      crashed 13h   ~/azm-dev-x     SMTP failures in dev-x
 2  claude      recent  14h   ~/gpu           AZM-OCR service deployment prep
 3  pi          old     2d    ~/seshr         Add Pi harness support
 4  opencode    old     5d    ~/fai           Remaining improvements in docs
 5  commandcode old     6d    ~/azm-catapult  Orchestrator Setup
```

Resume session 2 in its own directory:

```sh
seshr 2
```

Change how far back "recent" sessions go (default 24h):

```sh
seshr -since 72h
```

Add `-debug` to log skipped sessions and read errors to stderr (off by default).

List every session started in the current directory, current and past (any age; `-since` still sets the `recent`/`old` cutoff):

```sh
seshr --here
```

Numbers come from the `--here` list. Resume with the same flag: `seshr --here N`.

## States

| State | Meaning |
| --- | --- |
| `open` | The Claude Code process is still running. |
| `crashed` | Claude Code left a session file, but the process is gone. |
| `recent` | No process record. The session was updated within `-since`. |
| `old` | No process record, older than `-since`, shown only with `--here`. |

OpenCode, Command Code, and Pi have no process record, so their sessions are `recent` within `-since`, else `old`.

## Where it reads

Each tool's own directory override is honored, so a custom location is read the same way the tool reads it.

- Claude Code: `~/.claude/sessions/*.json` and `~/.claude/projects/*/*.jsonl`, or everything under `$CLAUDE_CONFIG_DIR`.
- OpenCode: `opencode.db` in `$XDG_DATA_HOME/opencode`, else the platform data directory, read-only. `$OPENCODE_DB` names the file instead, and a relative one resolves inside the data directory.
- Command Code: `~/.commandcode/projects/*/*.meta.json` and `*.checkpoints.jsonl`. The directory comes from `$HOME`; there is no separate override.
- Pi: `~/.pi/agent/sessions/*/*.jsonl`, or `$PI_CODING_AGENT_SESSION_DIR`, or `sessionDir` in `settings.json`. `$PI_CODING_AGENT_DIR` moves the agent directory that holds both.

The title is the AI title. If there is none, it is the last prompt. Command Code uses its session title, then the first prompt. Pi uses its session name, then the first prompt.

## Limits

- Claude Code may delete stale session files on its own. The `recent` rows cover that case.
- Command Code print-mode sessions record no directory. seshr rebuilds it from the project folder name, so a deleted directory may not resolve.
- A `sessionDir` set in a project's `.pi/settings.json` is not seen; only the global setting and the environment variables are.
- Windows is not supported.
