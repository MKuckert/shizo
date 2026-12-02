// Package shizo embeds the operator documentation (docs/*.md) and the agent
// skill (skills/shizo/SKILL.md) so a bare release binary can serve them via
// `shizo docs` and `shizo install *-skill` without any source checkout.
// It is the single file at the module root; the hook itself lives in src/.
package shizo

import "embed"

//go:embed docs/*.md
var Docs embed.FS

//go:embed skills/shizo/SKILL.md
var Skill []byte
