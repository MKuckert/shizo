package main

import _ "embed"

//go:embed shizo.sh
var embeddedWrapper []byte

//go:embed pi-shizo.ts
var embeddedPiExtension []byte

//go:embed opencode-shizo.js
var embeddedOpencodePlugin []byte
