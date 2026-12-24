package shizo

import "embed"

//go:embed docs/*.md
var Docs embed.FS

//go:embed skills/shizo/SKILL.md
var Skill []byte
