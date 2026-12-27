package main

import (
	"fmt"
	"slices"

	"shizo/src/gate"
)

const attestUsage = `shizo attest — record operator approval of a rule tier.

usage: shizo attest --global
       shizo attest [FILE]
       shizo attest --diff [--global | FILE]

--global attests the resolved global tier ($SHIZO_DIR/global/rules),
snapshotting the live PATH intersected with the trust-dir set alongside the
rules hash. With no --global, attests the project tier at FILE (default:
<cwd>/.shizo).

Run this outside the sandbox, after reviewing the rules. The hook recomputes
the hash on every command and denies everything on any divergence. A project
tier's hash covers its honored trust lines and the global rules it overrides,
which depend on the global tier. After attesting a project tier, one line names
each global rule it overrides. Writes to $SHIZO_DIR/attestations/. Never touches the hook
pipeline.

--diff writes nothing and works inside the sandbox: it prints the tier's
changes since its attestation as "- " (attested) and "+ " (current) lines in
normalized form, plus changes to the global tier's trusted PATH. Exit 0 = the
tier matches its record, 1 = it doesn't (changed, unattested, stale record,
PATH drift, or — for a project tier — an unattested global tier), 2 = error.`

func runAttest(c *cli, args []string) int {
	global, diff := false, false
	files, rc, done := c.parse(args, argSpec{max: 1, flags: map[string]flagFunc{"--global": on(&global), "--diff": on(&diff)}})
	if done {
		return rc
	}
	files = slices.DeleteFunc(files, func(f string) bool { return f == "" })
	if global && len(files) > 0 {
		return c.misuse("FILE is not allowed with --global")
	}
	if !diff && gate.InSandbox() {
		return c.fail(errInSandbox)
	}

	tier, err := gate.OperatorTier(global)
	if len(files) > 0 {
		tier, err = gate.NewTierFile(files[0], false)
	}
	if diff {
		return c.attestDiff(tier, err)
	}
	if err == nil {
		err = c.attest(tier)
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *cli) attest(tier gate.TierFile) error {
	parsed, err := tier.Read()
	if err != nil {
		return err
	}
	return c.attestParsed(tier, parsed)
}

func (c *cli) attestParsed(tier gate.TierFile, parsed *gate.Tier) error {
	if err := tier.Attest(parsed); err != nil {
		return err
	}
	fmt.Fprintln(c.stdout, newColorer(c.stdout).success(fmt.Sprintf("attested %s tier %s -> %s", parsed.Name(), tier.Path, tier.RecordPath())))
	for _, o := range parsed.SortedOverrides() {
		fmt.Fprintln(c.stdout, escapeHidden(overrideNote(o.Global)))
	}
	return nil
}

func overrideNote(global gate.Rule) string { return "overrides global: " + global.String() }
