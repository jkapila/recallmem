// Package recallmem holds the files embedded into the binary. go:embed cannot reach
// a parent directory, so the embeds live here beside them. The program is cmd/recallmem.
package recallmem

import _ "embed"

// ExampleConfig is config.example.toml. Its keys are all commented, so writing it is
// the same as writing the defaults.
//
//go:embed config.example.toml
var ExampleConfig string

// OMPExtension is the extension source for omp.
//
//go:embed extensions/omp/index.ts
var OMPExtension []byte

// PiExtension is the extension source for pi.
//
//go:embed extensions/pi/recallmem.ts
var PiExtension []byte

// InstructionsBlock is the marked rules block that `recallmem instructions install`
// adds to each agent's global rules file.
//
//go:embed instructions/recallmem.block.md
var InstructionsBlock string

// SkillMD is the recallmem skill that `recallmem instructions install` copies into
// each agent's skills folder.
//
//go:embed skills/recallmem/SKILL.md
var SkillMD string
