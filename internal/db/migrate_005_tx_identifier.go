package db

import (
	"database/sql"
	"fmt"
)

// migrate005TxIdentifier adds an `identifier` column to transactions for the
// provider-supplied stable id (Max's ARN, Cal's trnIntId). When present, it
// lets UpsertBatch find the existing pending row when the posted version
// arrives — even if the description was rewritten on settlement — and update
// it in place instead of inserting a duplicate.
//
// Existing rows have identifier = '' (backfill happens lazily: first re-ingest
// that matches by hash will fill in the identifier).
func migrate005TxIdentifier(tx *sql.Tx) error {
	stmts := []string{
		`ALTER TABLE transactions ADD COLUMN identifier TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX idx_tx_provider_identifier ON transactions(provider, identifier) WHERE identifier != ''`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return fmt.Errorf("exec %q: %w", firstLine(s), err)
		}
	}
	return nil
}
