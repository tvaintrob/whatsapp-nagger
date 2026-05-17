package db

import (
	"database/sql"
	"fmt"
)

// migrate006MemberGender adds a `gender` column to members. Hebrew verbs,
// adjectives, and pronouns conjugate by gender, so the LLM needs this hint
// to produce natural prose when addressing a specific member. Allowed values:
//
//	'm' — masculine
//	'f' — feminine
//	'u' — unknown / unspecified (default; LLM falls back to neutral phrasing)
//
// Existing rows default to 'u'; members can set their own via update_member.
func migrate006MemberGender(tx *sql.Tx) error {
	if _, err := tx.Exec(
		`ALTER TABLE members ADD COLUMN gender TEXT NOT NULL DEFAULT 'u'`,
	); err != nil {
		return fmt.Errorf("add gender column: %w", err)
	}
	return nil
}
