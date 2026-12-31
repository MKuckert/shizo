# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Versions up to 0.12 are described in the
[GitHub releases](https://github.com/MKuckert/shizo/releases).

## [Unreleased]

### Added

- The shizo agent skill can promote project rules to the global tier
  ([#90](https://github.com/MKuckert/shizo/pull/90)).

### Removed

- **Breaking:** the global directive `stdin allow|ask|deny`. Replace `stdin ask` with the
  rule `ask STDIN ANY` and `stdin deny` with `deny STDIN ANY`, below the directives, and
  delete `stdin allow`. Until then, a `stdin` line in either tier denies every command.
  Attest the edited tier again. Both rules also match commands that no other rule matches,
  and a project can override them ([#91](https://github.com/MKuckert/shizo/issues/91)).
