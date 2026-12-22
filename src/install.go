package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	shizo "shizo"
)

// The `install claude-hook` subcommand registers the shizo.sh wrapper as a
// PreToolUse/Bash hook in a Claude Code settings file (see
// docs/CLAUDE_CODE_HOOKS.md). Operator-only: it never touches the hook
// pipeline. It merges into whatever is already in the file and refuses to
// write over JSON it cannot parse. The pi-extension/opencode-plugin and
// claude-skill/agents-skill targets copy embedded assets with an idempotent,
// never-clobber render.

const installUsage = `shizo install — wire shizo into a coding agent. Operator-only;
never touches the hook pipeline.

usage: shizo install claude-hook [--project | --local | --global]
       shizo install pi-extension [--project | --global]
       shizo install opencode-plugin [--project | --global]
       shizo install claude-skill [--project | --global]
       shizo install agents-skill [--project | --global]

claude-hook registers the shizo.sh wrapper as a PreToolUse/Bash hook in a
Claude Code settings file, merging into whatever is already there; it writes
the wrapper next to the binary from the embedded source if missing.
pi-extension copies the embedded pi extension into pi's extension directory
with the materialized wrapper path written in (docs/PI.md), and creates
shizo.sh next to the binary if missing. The file ends in a checksum marker: an
untouched previous install (older source, stale wrapper path) is updated in
place, a hand-edited or foreign file is refused.
opencode-plugin copies the embedded OpenCode plugin into OpenCode's plugin
directory with the same idempotent render (docs/OPENCODE.md).
claude-skill writes the embedded shizo agent skill for Claude Code;
agents-skill writes it to the shared .agents/skills location read by Codex,
Copilot CLI, OpenCode, and pi (global: Codex and pi). The file ends in a
checksum marker: an untouched previous install is updated in place, a
hand-edited or foreign file is refused.

Flags:
  --project   claude-hook: .claude/settings.json in the cwd (default)
              pi-extension: .pi/extensions/shizo.ts in the cwd (default)
              opencode-plugin: .opencode/plugins/shizo.js in the cwd (default)
              claude-skill: .claude/skills/shizo/SKILL.md in the cwd (default)
              agents-skill: .agents/skills/shizo/SKILL.md in the cwd (default)
  --local     claude-hook only: .claude/settings.local.json in the cwd
  --global    claude-hook: $HOME/.claude/settings.json
              pi-extension: $HOME/.pi/agent/extensions/shizo.ts
              opencode-plugin: $HOME/.config/opencode/plugins/shizo.js
              claude-skill: $HOME/.claude/skills/shizo/SKILL.md
              agents-skill: $HOME/.agents/skills/shizo/SKILL.md

Exit 0 on success (or if already installed), 1 on an I/O or parse
problem, 2 on a usage problem.`

// installExe resolves this executable; var so tests can override.
var installExe = os.Executable

func runInstall(args []string, stdout, stderr io.Writer) int {
	usageErr := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "install: "+format+"\n\n%s\n", append(a, installUsage)...)
		return 2
	}

	target, targetFlag := "", ""
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-h", "--help":
			fmt.Fprintln(stdout, installUsage)
			return 0
		case "--project", "--local", "--global":
			if targetFlag != "" && targetFlag != a {
				return usageErr("%s and %s are mutually exclusive", targetFlag, a)
			}
			targetFlag = a
		default:
			if strings.HasPrefix(a, "-") {
				return usageErr("unknown argument %q", a)
			}
			positional = append(positional, a)
		}
	}
	if len(positional) != 1 {
		return usageErr("expected exactly one target: claude-hook, pi-extension, opencode-plugin, claude-skill, or agents-skill")
	}
	global := targetFlag == "--global"
	switch positional[0] {
	case "claude-hook":
	case "pi-extension", "opencode-plugin", "claude-skill", "agents-skill":
		if targetFlag == "--local" {
			return usageErr("%s has no --local scope", positional[0])
		}
		switch positional[0] {
		case "pi-extension":
			return installPiExtension(global, stdout, stderr)
		case "opencode-plugin":
			return installOpencodePlugin(global, stdout, stderr)
		case "claude-skill":
			return installSkill(skillTarget(".claude", global), stdout, stderr)
		default:
			return installSkill(skillTarget(".agents", global), stdout, stderr)
		}
	default:
		return usageErr("expected exactly one target: claude-hook, pi-extension, opencode-plugin, claude-skill, or agents-skill")
	}

	switch targetFlag {
	case "--global":
		target = filepath.Join(os.Getenv("HOME"), ".claude", "settings.json")
	case "--local":
		target = filepath.Join(".claude", "settings.local.json")
	default:
		target = filepath.Join(".claude", "settings.json")
	}

	cmd, err := ensureWrapper()
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}

	settings, err := readSettings(target)
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}

	changed, err := addBashHook(settings, cmd)
	if err != nil {
		fmt.Fprintf(stderr, "install: %s %v — fix or move it first\n", target, err)
		return 1
	}
	if !changed {
		fmt.Fprintf(stdout, "already installed -> %s\n", target)
		return 0
	}

	if err := writeSettings(target, settings); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "installed hook -> %s\n", target)
	return 0
}

// ensureWrapper resolves the shizo.sh next to the running binary, writing it
// from the embedded source if missing. We register the wrapper, never the
// binary (docs/CLAUDE_CODE_HOOKS.md). A present file that differs from the
// embedded source is refused, never overwritten: an operator may have patched
// it.
func ensureWrapper() (string, error) {
	dir, err := exeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "shizo.sh")
	cur, err := os.ReadFile(p)
	switch {
	case os.IsNotExist(err):
		if err := os.WriteFile(p, embeddedWrapper, 0o644); err != nil {
			return "", fmt.Errorf("cannot write wrapper %s: %w", p, err)
		}
		// WriteFile's mode is umask-masked; the hook needs the exec bit.
		if err := os.Chmod(p, 0o755); err != nil {
			return "", fmt.Errorf("cannot make wrapper %s executable: %w", p, err)
		}
	case err != nil:
		return "", fmt.Errorf("cannot read wrapper %s: %w", p, err)
	default:
		if !bytes.Equal(cur, embeddedWrapper) {
			return "", fmt.Errorf("%s differs from the wrapper built into this binary — review and remove it first", p)
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm()&0o100 == 0 {
			// Our own content, exec bit lost: restore it rather than register
			// a wrapper the hook cannot spawn.
			if err := os.Chmod(p, 0o755); err != nil {
				return "", fmt.Errorf("cannot make wrapper %s executable: %w", p, err)
			}
		}
	}
	return p, nil
}

// exeDir is the directory holding the running binary, symlinks resolved —
// the engine dir for every install method (make install, brew, ...). A brew
// keg dir is swapped for its version-independent opt link — only if that link
// points back at this keg — so a registered hook survives `brew upgrade` +
// `brew cleanup`.
func exeDir() (string, error) {
	exe, err := installExe()
	if err != nil {
		return "", fmt.Errorf("cannot locate the shizo binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	// Only an opt link that resolves to this very keg is used: a stale or
	// foreign opt dir would register a wrapper that is not ours.
	if opt := brewOptDir(dir); opt != "" {
		if r, err := filepath.EvalSymlinks(opt); err == nil && r == dir {
			return opt, nil
		}
	}
	return dir, nil
}

// brewOptDir maps <prefix>/Cellar/<formula>/<version>/bin to
// <prefix>/opt/<formula>/bin, or returns "" for any other dir. Pure.
func brewOptDir(dir string) string {
	if filepath.Base(dir) != "bin" {
		return ""
	}
	keg := filepath.Dir(dir)        // .../Cellar/<formula>/<version>
	formula := filepath.Dir(keg)    // .../Cellar/<formula>
	cellar := filepath.Dir(formula) // .../Cellar
	if filepath.Base(cellar) != "Cellar" {
		return ""
	}
	return filepath.Join(filepath.Dir(cellar), "opt", filepath.Base(formula), "bin")
}

// Quoted tokens in the embedded agent extensions that renderExtension
// replaces: the materialized wrapper path, so the installed extension spawns
// the wrapper this install wrote, and the source hash it compares with
// `shizo info` to notice it is stale (docs/PI.md, docs/OPENCODE.md).
const (
	wrapperPlaceholder = `"__SHIZO_WRAPPER__"`
	sourcePlaceholder  = `"__SHIZO_SOURCE__"`
)

// extensionMarkerFmt is the trailing checksum line of a rendered extension, a
// comment in both TS and JS (see withMarker).
const extensionMarkerFmt = "// shizo install: sha256=%x\n"

// sourceHash identifies an embedded extension source. A content hash, not the
// version: `version` is "dev" for every plain build, and most releases leave
// the extensions unchanged. Pure.
func sourceHash(src []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(src))
}

// renderExtension returns src with its own hash and the materialized wrapper
// path substituted for the placeholders, followed by a checksum marker. The
// path is JSON-quoted, a valid TS and JS string literal that escapes any
// special characters. Pure.
func renderExtension(src []byte, wrapperPath string) ([]byte, error) {
	for _, ph := range []string{wrapperPlaceholder, sourcePlaceholder} {
		if n := bytes.Count(src, []byte(ph)); n != 1 {
			return nil, fmt.Errorf("embedded extension has %d %s placeholders, want 1", n, ph)
		}
	}
	quoted, err := json.Marshal(wrapperPath)
	if err != nil {
		return nil, err
	}
	b := bytes.Replace(src, []byte(sourcePlaceholder), []byte(`"`+sourceHash(src)+`"`), 1)
	b = bytes.Replace(b, []byte(wrapperPlaceholder), quoted, 1)
	return withMarker(b, extensionMarkerFmt), nil
}

// isExtensionRender reports whether b is an untouched extension render from
// any shizo version (see hasMarker). Pure.
func isExtensionRender(b []byte) bool { return hasMarker(b, extensionMarkerFmt) }

// installExtension copies the embedded agent extension into target with the
// materialized wrapper path written in (docs/PI.md, docs/OPENCODE.md). The
// extension spawns that wrapper on every shell call, so a bare release binary
// self-installs completely — including on a no-op re-run. Idempotent: an
// identical regular file is left alone; an untouched previous render
// (isExtensionRender: an older source, or the binary moved) is updated in
// place; any other existing file is refused, never overwritten. Stale symlinks from older installs are
// replaced by the regular copy so they cannot dangle. The replacement is
// written to a temp file and renamed into place, so an existing extension is
// never missing or partially written.
func installExtension(project, global string, src []byte, kind string, useGlobal bool, stdout, stderr io.Writer) int {
	target := project
	if useGlobal {
		target = global
	}
	wrapperPath, err := ensureWrapper()
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	rendered, err := renderExtension(src, wrapperPath)
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	cur, err := os.ReadFile(target)
	if !os.IsNotExist(err) {
		if err != nil {
			fmt.Fprintf(stderr, "install: %s already exists — fix or move it first\n", target)
			return 1
		}
		if !bytes.Equal(cur, rendered) {
			if !isExtensionRender(cur) {
				fmt.Fprintf(stderr, "install: %s already exists with different content — fix or move it first\n", target)
				return 1
			}
			// A previous render of an older source or with a different wrapper
			// path (the binary moved since): update in place, like
			// claude-hook's stale entry.
		} else if fi, lerr := os.Lstat(target); lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
			fmt.Fprintf(stdout, "already installed -> %s\n", target)
			return 0
		}
		// else: identical content behind a symlink: migrate to a regular file
		// below.
	}
	// A broken symlink also reaches here (ReadFile saw IsNotExist); the
	// rename below replaces it, since rename does not follow symlinks.
	if err := atomicWrite(target, rendered); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "installed %s -> %s\n", kind, target)
	return 0
}

// atomicWrite writes b to target (0644, parent dirs created) via a temp file
// renamed into place, so an existing file is never missing or partially
// written. rename does not follow symlinks: a link at target is replaced.
func atomicWrite(target string, b []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".shizo-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp makes the file 0600; widen to the usual mode before the
	// rename, which lands in the same directory and preserves it
	// (writeSettings pattern).
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// skillMarkerFmt is the trailing line renderSkill appends: the sha256 of every
// byte before it. SKILL.md must open with YAML frontmatter, so the marker
// goes at the end, as an HTML comment markdown renderers hide.
const skillMarkerFmt = "<!-- shizo install: sha256=%x -->\n"

// renderSkill returns src followed by its checksum marker. Pure.
func renderSkill(src []byte) []byte { return withMarker(src, skillMarkerFmt) }

// isSkillRender reports whether b is an untouched skill render from any shizo
// version (see hasMarker). Pure.
func isSkillRender(b []byte) bool { return hasMarker(b, skillMarkerFmt) }

// withMarker returns src (newline-terminated) followed by a marker line: format
// applied to the sha256 of every byte before it. Pure.
func withMarker(src []byte, format string) []byte {
	body := append([]byte{}, src...)
	if len(body) > 0 && body[len(body)-1] != '\n' {
		body = append(body, '\n')
	}
	return fmt.Appendf(body, format, sha256.Sum256(body))
}

// hasMarker reports whether b's last line is a marker whose hash matches
// everything before it. A hand edit anywhere, a missing marker, or a foreign
// file is not. Pure.
func hasMarker(b []byte, format string) bool {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return false
	}
	body := b[:bytes.LastIndexByte(b[:len(b)-1], '\n')+1]
	return bytes.Equal(b[len(body):], fmt.Appendf(nil, format, sha256.Sum256(body)))
}

// skillTarget is <root>/skills/shizo/SKILL.md, root (.claude or .agents)
// relative to the cwd or, with global, under $HOME.
func skillTarget(root string, global bool) string {
	p := filepath.Join(root, "skills", "shizo", "SKILL.md")
	if global {
		return filepath.Join(os.Getenv("HOME"), p)
	}
	return p
}

// installSkill writes the embedded agent skill to target. Idempotent and
// never-clobber: an identical file is left alone, an untouched previous render
// (isSkillRender) is updated, anything else — a hand edit, a foreign file, a
// symlink or other non-regular file (Lstat, never followed) — is refused.
func installSkill(target string, stdout, stderr io.Writer) int {
	rendered := renderSkill(shizo.Skill)
	verb := "installed"
	fi, err := os.Lstat(target)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	case !fi.Mode().IsRegular():
		fmt.Fprintf(stderr, "install: %s already exists and is not a regular file — remove or move it first\n", target)
		return 1
	default:
		cur, err := os.ReadFile(target)
		if err != nil {
			fmt.Fprintf(stderr, "install: %v\n", err)
			return 1
		}
		if bytes.Equal(cur, rendered) {
			fmt.Fprintf(stdout, "already installed -> %s\n", target)
			return 0
		}
		if !isSkillRender(cur) {
			fmt.Fprintf(stderr, "install: %s already exists with different content — remove or move it first\n", target)
			return 1
		}
		verb = "updated"
	}
	if err := atomicWrite(target, rendered); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s skill -> %s\n", verb, target)
	return 0
}

// installPiExtension installs the pi extension into .pi/extensions/shizo.ts
// (project) or $HOME/.pi/agent/extensions/shizo.ts (--global).
func installPiExtension(global bool, stdout, stderr io.Writer) int {
	return installExtension(filepath.Join(".pi", "extensions", "shizo.ts"),
		filepath.Join(os.Getenv("HOME"), ".pi", "agent", "extensions", "shizo.ts"),
		embeddedPiExtension, "pi extension", global, stdout, stderr)
}

// opencodeConfigRoot mirrors OpenCode's global config root: $XDG_CONFIG_HOME
// when set, else $HOME/.config (packages/util/src/global-roots.ts). A plugin
// installed anywhere else is not discovered, so the gate would silently not run.
func opencodeConfigRoot() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return xdg
	}
	return filepath.Join(os.Getenv("HOME"), ".config")
}

// installOpencodePlugin installs the OpenCode plugin into
// .opencode/plugins/shizo.js (project) or <config root>/opencode/plugins/shizo.js
// (--global; $XDG_CONFIG_HOME or $HOME/.config, see opencodeConfigRoot).
func installOpencodePlugin(global bool, stdout, stderr io.Writer) int {
	return installExtension(filepath.Join(".opencode", "plugins", "shizo.js"),
		filepath.Join(opencodeConfigRoot(), "opencode", "plugins", "shizo.js"),
		embeddedOpencodePlugin, "opencode plugin", global, stdout, stderr)
}

func readSettings(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON (%v) — fix or move it first", path, err)
	}
	return m, nil
}

// addBashHook merges the command into hooks.PreToolUse's "Bash" matcher,
// creating any missing level. Returns false if the wrapper is already
// registered there (idempotent re-run). A key that exists with an unexpected
// shape is an error, never an overwrite: we refuse rather than silently drop
// a hand-edited value.
func addBashHook(settings map[string]any, cmd string) (bool, error) {
	hooks, err := objectAt(settings, "hooks")
	if err != nil {
		return false, err
	}
	if hooks == nil {
		hooks = map[string]any{}
		settings["hooks"] = hooks
	}
	pre, err := arrayAt(hooks, "PreToolUse")
	if err != nil {
		return false, err
	}

	var entry map[string]any
	for _, e := range pre {
		m, ok := e.(map[string]any)
		if !ok {
			return false, fmt.Errorf("has a non-object entry in hooks.PreToolUse")
		}
		if m["matcher"] == "Bash" {
			entry = m
			break
		}
	}
	if entry == nil {
		entry = map[string]any{"matcher": "Bash"}
		pre = append(pre, entry)
	}

	list, err := arrayAt(entry, "hooks")
	if err != nil {
		return false, err
	}
	// A wrapper entry already present is updated in place rather than
	// duplicated: a stale path from an earlier install root would otherwise
	// leave a dangling hook behind a false "already installed".
	for _, h := range list {
		m, ok := h.(map[string]any)
		if !ok {
			return false, fmt.Errorf("has a non-object entry in the Bash matcher's hooks")
		}
		s, _ := m["command"].(string)
		if !strings.HasSuffix(s, "shizo.sh") {
			continue
		}
		if s == cmd {
			return false, nil
		}
		m["command"] = cmd
		m["type"] = "command"
		hooks["PreToolUse"] = pre
		return true, nil
	}
	entry["hooks"] = append(list, map[string]any{"type": "command", "command": cmd})
	hooks["PreToolUse"] = pre
	return true, nil
}

// objectAt / arrayAt read a key that must be absent, null, or the expected
// JSON shape. Anything else is reported so the caller can refuse the write.
func objectAt(m map[string]any, key string) (map[string]any, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	o, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("has a non-object %q key", key)
	}
	return o, nil
}

func arrayAt(m map[string]any, key string) ([]any, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	a, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("has a non-array %q key", key)
	}
	return a, nil
}

func writeSettings(path string, settings map[string]any) error {
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp makes the file 0600; widen to the usual settings mode before
	// the rename, which lands in the same directory and preserves it.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
