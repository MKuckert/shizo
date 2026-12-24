package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

var confirmTerminal = func(stdout io.Writer) (in io.Reader, ok bool) {
	return os.Stdin, isTerminal(os.Stdin) && isTerminal(stdout)
}

func confirm(in io.Reader, stdout io.Writer, question string) bool {
	if f, ok := in.(*os.File); ok {
		if err := flushInput(f); err != nil {
			fmt.Fprintf(stdout, "cannot discard earlier terminal input: %s\n", err)
			return false
		}
	}
	fmt.Fprintf(stdout, "%s [y/N] ", question)
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil {
		fmt.Fprintln(stdout)
		return false
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

// mergeIntoTier reports errors as those of `shizo edit`, also when `shizo add` runs it.
func (c *cli) mergeIntoTier(tier tierFile, draft string) int {
	tier.path = tier.abs
	if err := c.confirmMerge(tier, draft); err != nil {
		edit := *c
		edit.name = "edit"
		return edit.fail(printableError(err))
	}
	return 0
}

func (c *cli) confirmMerge(tier tierFile, draft string) error {
	in, ok := confirmTerminal(c.stdout)
	if !ok {
		return errors.New("no terminal to confirm on: --merge needs stdin and stdout to be one")
	}
	before, err := readSnapshot(tier.path)
	if err != nil {
		return err
	}
	if tier.global && !before.exists {
		return errors.New("no global tier at " + tier.path)
	}
	merged, err := mergeRules(before.data, draft)
	if err != nil {
		return err
	}
	if report(c.stdout, validateFile(tier.path+" (merged)", merged, tier.scope())) != 0 {
		return errors.New("the merged tier has errors; nothing written")
	}
	cfg, err := parseTier(merged, tier.scope())
	if err != nil {
		return err
	}
	from, lines, err := changesSinceAttested(tier, cfg)
	if err != nil {
		return err
	}
	if len(lines) == 0 && merged == before.data {
		fmt.Fprintln(c.stdout, "nothing to merge: the tier already has these rules and is attested")
		return nil
	}
	fmt.Fprintf(c.stdout, "\n--- %s\n+++ merged %s tier %s\n", escapeHidden(from), cfg.tier(), escapeHidden(tier.path))
	printDiffLines(c.stdout, newColorer(c.stdout), lines)
	if len(lines) == 0 {
		fmt.Fprintln(c.stdout, "(no change: the merge restores the attested rules)")
	}
	if !confirm(in, c.stdout, "\nWrite and attest this tier?") {
		fmt.Fprintln(c.stdout, "declined — nothing written")
		return nil
	}

	err = atomicReplace(tier.path, []byte(merged), before.mode, func() error {
		now, err := readSnapshot(tier.path)
		if err == nil && now != before {
			err = errors.New("the tier changed on disk in the meantime; nothing written, run the command again")
		}
		return err
	})
	if err != nil {
		return err
	}
	if err := c.attestParsed(tier, cfg); err != nil {
		flag := ""
		if tier.global {
			flag = " --global"
		}
		return fmt.Errorf("the tier is written but not attested (%w); check `shizo attest --diff%s`, then run `shizo attest%s`", err, flag, flag)
	}
	return nil
}

type snapshot struct {
	exists bool
	mode   fs.FileMode
	data   string
}

func readSnapshot(path string) (snapshot, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return snapshot{mode: 0o644}, nil
	}
	if err != nil {
		return snapshot{}, err
	}
	if !fi.Mode().IsRegular() {
		return snapshot{}, errors.New("not a regular file, change it with plain `shizo edit`: " + path)
	}
	data, err := os.ReadFile(path)
	return snapshot{true, fi.Mode().Perm(), string(data)}, err
}

func changesSinceAttested(tier tierFile, cfg *config) (from string, lines []string, err error) {
	rec, err := readAttestRecord(tier.recordPath())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		rec, from = attestRecord{}, "no attestation record for "+cfg.tier()+" tier"
	case err != nil:
		return "", nil, err
	case !rec.current() || !rec.intact():
		rec, from = attestRecord{}, "no usable attestation record for "+cfg.tier()+" tier"
	default:
		from = fmt.Sprintf("attested %s tier (%s by %s)", cfg.tier(), rec.fields["attested-at"], rec.fields["attested-by"])
	}
	lines = pairLines(diffLines(rec.rules, cfg.canonical()))
	if tier.global {
		drift := pathDriftLines(cfg, rec)
		if rec.fields == nil && len(drift) > 0 {
			drift = drift[1:]
		}
		lines = append(lines, drift...)
	}
	return from, lines, nil
}
