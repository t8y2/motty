package store

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Outcomes of an audited call.
const (
	AuditOK      = "ok"      // the call ran and returned a result
	AuditFailed  = "failed"  // it ran and failed, or could not run
	AuditRefused = "refused" // the gate or the policy refused it
)

// MaxAuditSummaryBytes bounds the summary of one audited call.
const MaxAuditSummaryBytes = 512

// AuditEntry is one call an agent made through the stdio MCP server.
type AuditEntry struct {
	ID        int64
	At        time.Time
	HostID    string
	HostLabel string
	Tool      string
	// Summary is the command, or the path, the call was about; never its output.
	Summary string
	Outcome string
}

// RecordAudit appends one entry. The summary is cut at MaxAuditSummaryBytes on a
// character boundary.
func (s *Store) RecordAudit(entry AuditEntry) error {
	if entry.Tool == "" || entry.Outcome == "" {
		return fmt.Errorf("%w: audit entry needs a tool and an outcome", ErrInvalid)
	}
	summary := entry.Summary
	if len(summary) > MaxAuditSummaryBytes {
		cut := MaxAuditSummaryBytes
		for cut > 0 && !utf8.RuneStart(summary[cut]) {
			cut--
		}
		summary = summary[:cut]
	}
	summary = strings.ToValidUTF8(summary, "�")
	at := entry.At
	if at.IsZero() {
		at = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO agent_audit(at, host_id, host_label, tool, summary, outcome) VALUES(?,?,?,?,?,?)`,
		at.UnixNano(), entry.HostID, entry.HostLabel, entry.Tool, summary, entry.Outcome)
	return wrapDB(err)
}

// Audit returns the most recent entries, newest first. A limit of zero or less
// means DefaultListLimit, and it is capped at MaxListLimit.
func (s *Store) Audit(limit int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)
	rows, err := s.db.Query(`SELECT id, at, host_id, host_label, tool, summary, outcome FROM agent_audit ORDER BY at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	return scanAudit(rows, limit, nil)
}

func scanAudit(rows *sql.Rows, limit int, scope map[string]bool) ([]AuditEntry, error) {
	var entries []AuditEntry
	for len(entries) < limit && rows.Next() {
		var entry AuditEntry
		var at int64
		if err := rows.Scan(&entry.ID, &at, &entry.HostID, &entry.HostLabel, &entry.Tool, &entry.Summary, &entry.Outcome); err != nil {
			return nil, wrapDB(err)
		}
		if scope != nil && slices.ContainsFunc(strings.Split(entry.HostID, ","), func(id string) bool { return !scope[id] }) {
			continue
		}
		entry.At = toTime(at)
		entries = append(entries, entry)
	}
	return entries, wrapDB(rows.Err())
}

// AuditForHosts returns the most recent entries that concern at least one of
// the given hosts, newest first. A call on several hosts keeps their ids in one
// comma-separated column, so each id is matched as a whole element: ids contain
// characters that LIKE treats as wildcards. No hosts means no entries.
func (s *Store) AuditForHosts(hostIDs []string, limit int) ([]AuditEntry, error) {
	return s.AuditInHostScope(hostIDs, limit, nil)
}

// AuditInHostScope counts a multi-host call toward the limit only when every
// host involved is in scope. Its summary can describe any of those hosts.
// A nil scope includes every entry matching hostIDs.
func (s *Store) AuditInHostScope(hostIDs []string, limit int, scope map[string]bool) ([]AuditEntry, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)
	conditions := make([]string, len(hostIDs))
	args := make([]any, 0, len(hostIDs)+1)
	for index, id := range hostIDs {
		conditions[index] = `instr(',' || host_id || ',', ',' || ? || ',') > 0`
		args = append(args, id)
	}
	query := `SELECT id, at, host_id, host_label, tool, summary, outcome FROM agent_audit WHERE ` +
		strings.Join(conditions, ` OR `) + ` ORDER BY at DESC, id DESC`
	if scope == nil {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	return scanAudit(rows, limit, scope)
}

// PruneAudit deletes the entries older than before and says how many went.
func (s *Store) PruneAudit(before time.Time) (int, error) {
	result, err := s.db.Exec(`DELETE FROM agent_audit WHERE at < ?`, before.UnixNano())
	if err != nil {
		return 0, wrapDB(err)
	}
	n, _ := result.RowsAffected()
	return int(n), nil
}

// ClearAudit deletes every entry.
func (s *Store) ClearAudit() error {
	_, err := s.db.Exec(`DELETE FROM agent_audit`)
	return wrapDB(err)
}
