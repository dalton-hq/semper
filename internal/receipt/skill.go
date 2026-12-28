package receipt

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

//go:embed skill.md
var skill string

// Skill is the Run receipt skill (DESIGN 6.2), exactly as Semper shows it.
func Skill() string { return skill }

// SkillSHA256 is the hex SHA-256 of Skill: it says which text a person saved.
func SkillSHA256() string {
	sum := sha256.Sum256([]byte(skill))
	return hex.EncodeToString(sum[:])
}

// InstructionLine is the line to paste into a bot's instructions. With no
// duty id it leaves the duty out, and the skill tells the bot to use null.
func InstructionLine(dutyID string) string {
	const line = "End every run with the Run receipt skill."
	if dutyID == "" {
		return line
	}
	return line + " Your duty id is " + dutyID + "."
}
