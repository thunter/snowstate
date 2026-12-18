package snowflake

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	sf "github.com/snowflakedb/gosnowflake/v2"

	"github.com/thunter/snowstate/pkg/snowstate/store"
)

// txn implements store.Tx over one Snowflake transaction.
type txn struct {
	s  *Store
	tx *sql.Tx
}

// GetLock reads the lock inside the transaction. In hybrid mode the row is
// locked FOR UPDATE, so a holder's write cannot interleave with a force-unlock
// and a new acquire: those wait until this transaction ends.
func (t *txn) GetLock(ctx context.Context, key string) (*store.Lock, error) {
	suffix := ""
	if t.s.opts.LockMode == LockHybrid {
		suffix = " FOR UPDATE"
	}
	return t.s.getLock(ctx, t.tx, key, suffix)
}

// PeekLock implements store.Tx.
func (t *txn) PeekLock(ctx context.Context, key string) (*store.Lock, error) {
	return t.s.getLock(ctx, t.tx, key, "")
}

func lockArgs(l *store.Lock) []any {
	var raw sql.NullString
	if len(l.RawJSON) > 0 {
		raw = sql.NullString{String: string(l.RawJSON), Valid: true}
	}
	var created sql.NullString
	if !l.Created.IsZero() {
		created = sql.NullString{String: l.Created.UTC().Format(time.RFC3339Nano), Valid: true}
	}
	return []any{l.Key, l.LockID, l.Source, nullStr(l.Operation), nullStr(l.Who), nullStr(l.Info),
		nullStr(l.TFVersion), nullStr(l.Path), created, raw,
		l.AcquiredAt.UTC().Format(time.RFC3339Nano), nullStr(l.AcquiredBy)}
}

// InsertLock implements store.Tx. The primary key on the hybrid LOCKS table
// makes this the atomic acquire.
func (t *txn) InsertLock(ctx context.Context, l *store.Lock) (bool, error) {
	if t.s.opts.LockMode == LockStandard {
		return t.insertLockStandard(ctx, l)
	}
	_, err := t.s.exec(ctx, t.tx, "lock_insert",
		"INSERT INTO "+t.s.dataTable(l.Key, "LOCKS")+" ("+lockColumns+") "+
			"SELECT ?, ?, ?, ?, ?, ?, ?, ?, TO_TIMESTAMP_TZ(?), ?, TO_TIMESTAMP_TZ(?), ?", lockArgs(l)...)
	if isPrimaryKeyViolation(err) {
		return false, nil
	}
	return err == nil, err
}

// DeleteLock implements store.Tx.
func (t *txn) DeleteLock(ctx context.Context, key, lockID string) (bool, error) {
	if t.s.opts.LockMode == LockStandard {
		return t.deleteLockStandard(ctx, key, lockID)
	}
	stmt := "DELETE FROM " + t.s.dataTable(key, "LOCKS") + " WHERE STATE_KEY = ?"
	args := []any{key}
	if lockID != "" {
		stmt += " AND LOCK_ID = ?"
		args = append(args, lockID)
	}
	res, err := t.s.exec(ctx, t.tx, "lock_delete", stmt, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// GetState implements store.Tx.
func (t *txn) GetState(ctx context.Context, key string) (*store.StateMeta, error) {
	return t.s.getState(ctx, t.tx, key)
}

// InsertVersion implements store.Tx.
func (t *txn) InsertVersion(ctx context.Context, v *store.Version) error {
	status, reason, rules, rows := inventoryHeader(v.Inventory)
	var source, repositoryURL, commit, ref, runURL, modulePath sql.NullString
	var uncommitted sql.NullBool
	if p := v.Provenance; p != nil {
		source, repositoryURL, commit, ref = nullStr(p.Source), nullStr(p.RepositoryURL), nullStr(p.Commit), nullStr(p.Ref)
		runURL, modulePath = nullStr(p.RunURL), nullStr(p.ModulePath)
		if p.Uncommitted != nil {
			uncommitted = sql.NullBool{Bool: *p.Uncommitted, Valid: true}
		}
	}
	columns := "VERSION_ID, STATE_KEY, SERIAL, LINEAGE, TF_VERSION, STATE_MD5, SIZE_BYTES, STORAGE," +
		" CONTENT_ZLIB, STAGE_PATH, LOCK_ID, CREATED_BY, RESTORED_FROM," +
		" INVENTORY_STATUS, INVENTORY_REASON, INVENTORY_RULES, INVENTORY_ROWS," +
		" PROVENANCE_SOURCE, REPOSITORY_URL, COMMIT_SHA, GIT_REF, UNCOMMITTED_CHANGES, RUN_URL, MODULE_PATH"
	args := []any{v.ID, v.Key, v.Serial, v.Lineage, nullStr(v.TFVersion), v.MD5, v.SizeBytes, v.Storage,
		sf.DataTypeBinary, v.Content,
		nullStr(v.StagePath), nullStr(v.LockID), nullStr(v.CreatedBy), nullStr(v.RestoredFrom)}
	provenance := []any{source, repositoryURL, commit, ref, uncommitted, runURL, modulePath}
	table := t.s.dataTable(v.Key, "STATE_VERSIONS")
	if v.InventoryFrom != "" {
		// The Inventory columns come from the source version's row (D91).
		res, err := t.s.exec(ctx, t.tx, "version_insert_copy",
			"INSERT INTO "+table+" ("+columns+") SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,"+
				" s.INVENTORY_STATUS, s.INVENTORY_REASON, s.INVENTORY_RULES, s.INVENTORY_ROWS, ?, ?, ?, ?, ?, ?, ?"+
				" FROM "+table+" s WHERE s.VERSION_ID = ? AND s.STATE_KEY = ?",
			append(append(args, provenance...), v.InventoryFrom, v.Key)...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return store.ErrNotFound // the source version is gone
		}
		return t.copyInventory(ctx, v)
	}
	_, err := t.s.exec(ctx, t.tx, "version_insert",
		"INSERT INTO "+table+" ("+columns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		append(append(args, status, reason, rules, rows), provenance...)...)
	if err != nil || v.Inventory == nil {
		return err
	}
	return t.insertInventory(ctx, v)
}

// inventoryTable is a table holding a version's Inventory rows, with its
// columns after VERSION_ID.
type inventoryTable struct{ name, columns string }

var (
	instancesTable = inventoryTable{"STATE_INSTANCES", "STATE_KEY, ADDRESS, RESOURCE_ADDRESS, CONFIG_ADDRESS, MODE," +
		" RESOURCE_TYPE, RESOURCE_NAME, MODULE, PROVIDER, INDEX_KEY, STATUS, DEPOSED, IDENTIFYING_ATTRIBUTES"}
	dependenciesTable = inventoryTable{"STATE_DEPENDENCIES", "STATE_KEY, FROM_ADDRESS, FROM_RESOURCE, TO_ADDRESS, TO_RESOURCE"}
	modulesTable      = inventoryTable{"STATE_MODULES", "STATE_KEY, PATH, PARENT, NAME"}
	outputsTable      = inventoryTable{"STATE_OUTPUTS", "STATE_KEY, NAME, TYPE, SENSITIVE"}
	linksTable        = inventoryTable{"STATE_LINKS", "STATE_KEY, FROM_ADDRESS, FROM_RESOURCE, BACKEND, TARGET_KEY"}
	inventoryTables   = []inventoryTable{instancesTable, dependenciesTable, modulesTable, outputsTable, linksTable}
)

// ReplaceInventory implements store.Tx. It needs UPDATE on STATE_VERSIONS
// and DELETE on the Inventory tables, which only the admin role has (D92).
// The version's row is updated first, so a second rebuild of the same
// version waits on its lock and then deletes these rows, rather than both
// adding theirs.
func (t *txn) ReplaceInventory(ctx context.Context, v *store.Version) error {
	status, reason, rules, rows := inventoryHeader(v.Inventory)
	res, err := t.s.exec(ctx, t.tx, "inventory_replace",
		"UPDATE "+t.s.dataTable(v.Key, "STATE_VERSIONS")+" SET INVENTORY_STATUS = ?, INVENTORY_REASON = ?,"+
			" INVENTORY_RULES = ?, INVENTORY_ROWS = ? WHERE VERSION_ID = ? AND STATE_KEY = ?",
		status, reason, rules, rows, v.ID, v.Key)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return store.ErrNotFound
	}
	for _, table := range inventoryTables {
		if _, err := t.s.exec(ctx, t.tx, "inventory_clear",
			"DELETE FROM "+t.s.dataTable(v.Key, table.name)+" WHERE VERSION_ID = ? AND STATE_KEY = ?", v.ID, v.Key); err != nil {
			return err
		}
	}
	if v.Inventory == nil {
		return nil
	}
	return t.insertInventory(ctx, v)
}

// inventoryHeader is an Inventory's columns on STATE_VERSIONS, all NULL when
// there is none.
func inventoryHeader(inv *store.Inventory) (status, reason, rules sql.NullString, rows sql.NullInt64) {
	if inv == nil {
		return
	}
	return nullStr(inv.Status), nullStr(inv.Reason), nullStr(inv.Rules), sql.NullInt64{Int64: int64(inv.Rows()), Valid: true}
}

// copyInventory copies the Inventory rows of v.InventoryFrom to v inside
// Snowflake, so the rows never leave it and the body is not parsed again.
func (t *txn) copyInventory(ctx context.Context, v *store.Version) error {
	for _, table := range inventoryTables {
		name := t.s.dataTable(v.Key, table.name)
		if _, err := t.s.exec(ctx, t.tx, "inventory_copy",
			"INSERT INTO "+name+" (VERSION_ID, "+table.columns+") SELECT ?, "+table.columns+" FROM "+name+
				" WHERE VERSION_ID = ? AND STATE_KEY = ?", v.ID, v.InventoryFrom, v.Key); err != nil {
			return err
		}
	}
	return nil
}

// inventoryBatch keeps each insert well under the driver's array-binding
// threshold, so rows are bound inline rather than staged.
const inventoryBatch = 500

// insertInventory writes the version's Inventory rows in batches, in the same
// transaction as the version (D80).
func (t *txn) insertInventory(ctx context.Context, v *store.Version) error {
	inv := v.Inventory
	instances := make([][]any, len(inv.Instances))
	for n, i := range inv.Instances {
		var identity sql.NullString
		if len(i.Identifying) > 0 {
			b, err := json.Marshal(i.Identifying)
			if err != nil {
				return err
			}
			identity = sql.NullString{String: string(b), Valid: true}
		}
		instances[n] = []any{v.ID, v.Key, i.Address, i.Resource, i.ConfigAddress, i.Mode, i.Type, i.Name,
			nullStr(i.Module), nullStr(i.Provider), nullStr(i.IndexKey), nullStr(i.Status), nullStr(i.Deposed), identity}
	}
	deps := make([][]any, len(inv.Dependencies))
	for n, d := range inv.Dependencies {
		deps[n] = []any{v.ID, v.Key, d.From, d.FromResource, d.To, nullStr(d.ToResource)}
	}
	modules := make([][]any, len(inv.Modules))
	for n, m := range inv.Modules {
		modules[n] = []any{v.ID, v.Key, m.Path, nullStr(m.Parent), m.Name}
	}
	outputs := make([][]any, len(inv.Outputs))
	for n, o := range inv.Outputs {
		outputs[n] = []any{v.ID, v.Key, o.Name, nullStr(o.Type), o.Sensitive}
	}
	links := make([][]any, len(inv.StateLinks))
	for n, l := range inv.StateLinks {
		links[n] = []any{v.ID, v.Key, l.From, l.FromResource, nullStr(l.Backend), nullStr(l.TargetKey)}
	}
	for _, table := range []struct {
		inventoryTable
		rows [][]any
	}{{instancesTable, instances}, {dependenciesTable, deps}, {modulesTable, modules}, {outputsTable, outputs}, {linksTable, links}} {
		if err := t.insertRows(ctx, t.s.dataTable(v.Key, table.name), "VERSION_ID, "+table.columns, table.rows); err != nil {
			return err
		}
	}
	return nil
}

// insertRows inserts rows in batches of inventoryBatch.
func (t *txn) insertRows(ctx context.Context, table, columns string, rows [][]any) error {
	for start := 0; start < len(rows); start += inventoryBatch {
		batch := rows[start:min(start+inventoryBatch, len(rows))]
		placeholder := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(batch[0])), ", ") + ")"
		values := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch)*len(batch[0]))
		for _, row := range batch {
			values = append(values, placeholder)
			args = append(args, row...)
		}
		if _, err := t.s.exec(ctx, t.tx, "inventory_insert",
			"INSERT INTO "+table+" ("+columns+") VALUES "+strings.Join(values, ", "), args...); err != nil {
			return err
		}
	}
	return nil
}

// PutState implements store.Tx.
func (t *txn) PutState(ctx context.Context, m *store.StateMeta) error {
	_, err := t.s.exec(ctx, t.tx, "state_merge",
		"MERGE INTO "+t.s.dataTable(m.Key, "STATES")+` t USING (SELECT
			?::VARCHAR AS STATE_KEY, ?::VARCHAR AS PROJECT, ?::VARCHAR AS CURRENT_VERSION_ID,
			?::NUMBER(38,0) AS SERIAL, ?::VARCHAR AS LINEAGE, ?::VARCHAR AS TF_VERSION,
			?::VARCHAR AS STATE_MD5, ?::NUMBER(38,0) AS SIZE_BYTES, ?::VARCHAR AS UPDATED_BY) s
		ON t.STATE_KEY = s.STATE_KEY
		WHEN MATCHED THEN UPDATE SET CURRENT_VERSION_ID = s.CURRENT_VERSION_ID, SERIAL = s.SERIAL,
			LINEAGE = s.LINEAGE, TF_VERSION = s.TF_VERSION, STATE_MD5 = s.STATE_MD5,
			SIZE_BYTES = s.SIZE_BYTES, UPDATED_AT = CURRENT_TIMESTAMP(), UPDATED_BY = s.UPDATED_BY,
			DELETED_AT = NULL
		WHEN NOT MATCHED THEN INSERT (STATE_KEY, PROJECT, CURRENT_VERSION_ID, SERIAL, LINEAGE,
			TF_VERSION, STATE_MD5, SIZE_BYTES, UPDATED_BY)
		VALUES (s.STATE_KEY, s.PROJECT, s.CURRENT_VERSION_ID, s.SERIAL, s.LINEAGE, s.TF_VERSION,
			s.STATE_MD5, s.SIZE_BYTES, s.UPDATED_BY)`,
		m.Key, m.Project, m.CurrentVersionID, m.Serial, m.Lineage, nullStr(m.TFVersion),
		m.MD5, m.SizeBytes, nullStr(m.UpdatedBy))
	return err
}

// SoftDeleteState implements store.Tx.
func (t *txn) SoftDeleteState(ctx context.Context, key, by string) error {
	_, err := t.s.exec(ctx, t.tx, "state_delete",
		"UPDATE "+t.s.dataTable(key, "STATES")+
			" SET DELETED_AT = CURRENT_TIMESTAMP(), UPDATED_AT = CURRENT_TIMESTAMP(), UPDATED_BY = ?"+
			" WHERE STATE_KEY = ?", nullStr(by), key)
	return err
}

// InsertAudit implements store.Tx.
func (t *txn) InsertAudit(ctx context.Context, e *store.AuditEvent) error {
	return t.s.insertAudit(ctx, t.tx, t.s.schemaFor(e.Key), []store.AuditEvent{*e})
}

// insertLockStandard is the EXPERIMENTAL acquire from SPEC §6.5: seed an empty
// row, claim it only if unclaimed, then confirm the claim. Standard tables have
// no enforced primary key, so see decisions.md before relying on this.
func (t *txn) insertLockStandard(ctx context.Context, l *store.Lock) (bool, error) {
	table := t.s.dataTable(l.Key, "LOCKS")
	if _, err := t.s.exec(ctx, t.tx, "lock_seed",
		"MERGE INTO "+table+` t USING (SELECT ?::VARCHAR AS STATE_KEY) s ON t.STATE_KEY = s.STATE_KEY
		WHEN NOT MATCHED THEN INSERT (STATE_KEY) VALUES (s.STATE_KEY)`, l.Key); err != nil {
		return false, err
	}
	args := lockArgs(l)
	claim := append(args[1:len(args):len(args)], l.Key)
	if _, err := t.s.exec(ctx, t.tx, "lock_claim",
		"UPDATE "+table+` SET LOCK_ID = ?, SOURCE = ?, OPERATION = ?, WHO = ?, INFO = ?, TF_VERSION = ?,
			LOCK_PATH = ?, LOCK_CREATED = TO_TIMESTAMP_TZ(?), LOCK_INFO = ?,
			ACQUIRED_AT = TO_TIMESTAMP_TZ(?), ACQUIRED_BY = ?
		WHERE STATE_KEY = ? AND LOCK_ID IS NULL`, claim...); err != nil {
		return false, err
	}
	cur, err := t.s.getLock(ctx, t.tx, l.Key, "")
	if err != nil {
		return false, err
	}
	return cur != nil && cur.LockID == l.LockID, nil
}

// deleteLockStandard clears the row rather than deleting it, so the next
// acquire does not have to race on the seed MERGE.
func (t *txn) deleteLockStandard(ctx context.Context, key, lockID string) (bool, error) {
	stmt := "UPDATE " + t.s.dataTable(key, "LOCKS") + ` SET LOCK_ID = NULL, SOURCE = NULL, OPERATION = NULL,
		WHO = NULL, INFO = NULL, TF_VERSION = NULL, LOCK_PATH = NULL, LOCK_CREATED = NULL, LOCK_INFO = NULL,
		ACQUIRED_BY = NULL WHERE STATE_KEY = ? AND LOCK_ID IS NOT NULL`
	args := []any{key}
	if lockID != "" {
		stmt += " AND LOCK_ID = ?"
		args = append(args, lockID)
	}
	res, err := t.s.exec(ctx, t.tx, "lock_clear", stmt, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
