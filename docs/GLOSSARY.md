# Glossary

The terms used in shizo's rules, reasons, and documentation.

## Roles and setup

**Harness**:
The program that runs the agent and offers it a shell tool, such as Claude Code or
Codex.
_Avoid_: client, host

**Operator**:
The human who owns the **rules**, records **attestations**, and answers an **ask**.
_Avoid_: user, admin

**Adapter**:
The part of shizo that translates one **harness**'s input and output format.

**Hook**:
The call a **harness** makes to shizo before it runs a command.

**Wrapper**:
`shizo.sh`, the script registered as the **hook** for Claude Code, pi, and OpenCode. It
turns a crash or unreadable output into a **deny**.

**Engine**:
The installed shizo binary together with its **wrapper**.

**Sandbox**:
The operating system boundary around the agent, normally `nono`. It limits what a
running command can touch; shizo decides whether the command starts.

**Project directory**:
The directory the session was started in. It selects the **project tier**, wherever a
command runs.
_Avoid_: cwd, workspace root

**Workspace**:
The files the agent works on, usually the **project directory** and everything below.

## Policy

**Rule**:
One line that allows, asks for, or denies the commands it matches.
_Avoid_: permission, pattern

**Directive**:
One line that configures shizo itself, such as `trust` or `sandbox`. It belongs in the
**global tier**, unless it is a **project trust** or **default deny**.

**Tier**:
A file of **rules**, either global or project.
_Avoid_: level, scope, config

**Global tier**:
The required file `~/.shizo/global/rules`. It applies to every project.

**Project tier**:
The optional `.shizo` in the **project directory**. It adds **rules** and
can **override** global ones.

**Trusted directory**:
A directory whose programs may run if a **rule** allows them. Programs elsewhere are
denied.
_Avoid_: safe path, allowlisted path

**Project trust**:
A **trusted directory** that a **project tier** adds inside its own **project
directory**. It needs the global `project-trust under-cwd`.

**Default deny**:
The **directive** `default deny` of a **project tier**. It turns the **verdict** for
**unmatched** commands into **deny**.

**Override**:
A **project tier**'s **rule** that lifts a stricter **rule** of the **global tier** for the
commands it matches, because it lies entirely within it. It needs `sandbox nono` and is part
of the **attestation**.
_Avoid_: exception, exemption

**Reason**:
The text shown with a decision. A `deny` or `ask` **rule** can add its own with
`reason "…"`.

**Attestation**:
The **operator**'s recorded approval of a **tier**'s exact **rules**.
_Avoid_: signature, checksum

**Starter rules**:
The **global tier** that a new source install begins with, `conf/global-rules.starter`.

## Decisions

**Decision**:
What shizo answers for a whole command: **allow**, **ask**, or **deny**.
_Avoid_: result, permission

**Allow**:
The command runs without a prompt.

**Ask**:
The **operator** decides. **Harnesses** that can't be relied on to prompt get a **deny**
instead.

**Deny**:
The command is blocked, and the agent sees the **reason**.
_Avoid_: reject, block

**Unmatched**:
A command that no **rule** matches. It counts as **ask**, **defers** under
`returntype automode`, or is a **deny** under **default deny**.

**Defer**:
Give no **decision** and leave the command to the **harness**'s own permissions.

**Verdict**:
The result for one **segment**. The strictest verdict becomes the **decision**.

**Fail closed**:
Deny whatever can't be verified, including every error in shizo itself.

**Unconditional denial**:
A **deny** for a command name such as `eval` or `xargs` that no **rule** can lift.

**Structural denial**:
A **deny** for the form of a command, such as a variable or a heredoc, that no **rule**
can lift.

**Safe builtin**:
One of the few shell builtins, such as `cd` or `echo`, that need no **rule**.

## Matching

**Segment**:
One command within a pipe, chain, or **substitution**, with its own **verdict**.
_Avoid_: part, subcommand

**Token**:
One argument as the program would receive it, after quotes and backslashes are resolved.

**Argv**:
All **tokens** of a **segment**, starting with the command name.

**Command token**:
The first **token** of a **rule**: a bare name such as `git`, or an absolute path.

**Resolution**:
Finding the program that Bash would run, and checking that it is in a **trusted
directory**.

**ANY**:
A keyword in a **rule** for zero or more **tokens**.

**HAS**:
A keyword in a **rule** for one flag at any later position.

**Stdin-fed**:
Said of a **segment** whose input comes from a pipe or redirect. `STDIN` limits a
**rule** to these.

**Substitution**:
A nested command, `$(…)` or `<(…)`. The outer **segment** sees it as the **token**
`<subst>`.

**Exec wrapper**:
A program that starts another one, such as `timeout` or `nice`, so that **rules** see
only the wrapper.
