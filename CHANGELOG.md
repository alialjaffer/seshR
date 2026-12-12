# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.0] - 2026-12-12

### Added

- List and resume Command Code sessions from `~/.commandcode/projects`.
- List and resume Pi sessions from `~/.pi/agent/sessions`.
- Honor each tool's custom directory: `CLAUDE_CONFIG_DIR`, `XDG_DATA_HOME` and `OPENCODE_DB`, and Pi's `PI_CODING_AGENT_DIR`, `PI_CODING_AGENT_SESSION_DIR`, and `sessionDir` setting.

### Fixed

- Find OpenCode's database in the macOS data directory.

## [0.1.1] - 2026-11-17

### Added

- bash and zsh completion, installed by Homebrew and `make install`.
- `make brew` replaces the local install with the Homebrew one.
- `make clean` removes the built binary.

### Changed

- CI skips runs for changes to `Formula/**`.

## [0.1.0] - 2026-11-17

### Added

- List Claude Code and OpenCode sessions with state, age, directory, and title.
- `--here` lists every session started in the current directory.
- Resume a session by number from any directory.
- `seshr --version` and `seshr upgrade`. Homebrew installs run `brew upgrade`; others download the checksum-verified release binary.
- Homebrew formula in `alialjaffer/homebrew-tap`.
