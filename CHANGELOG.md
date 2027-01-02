# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Versions up to 0.12 are described in the
[GitHub releases](https://github.com/MKuckert/shizo/releases).

## [Unreleased]

### Added

- The shizo agent skill can promote project rules to the global tier
  ([#90](https://github.com/MKuckert/shizo/pull/90)).

### Changed

- `shizo.sh` starts two fewer programs, so each hook run takes about 3 ms less.

### Removed

- **Breaking:** the global directive `stdin allow|ask|deny`. A `stdin` line in
  either tier now denies every command. Replace `stdin ask` with the rule `ask STDIN ANY`
  and `stdin deny` with `deny STDIN ANY`, delete `stdin allow`, and attest the tier again.
  Unlike the directive, the rules also match otherwise unmatched commands, and a project
  can override them ([#91](https://github.com/MKuckert/shizo/issues/91)).
