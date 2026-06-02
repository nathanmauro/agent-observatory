package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

// Stage 2 of the correlation spine: session-level lineage and a materialized transitive
// closure, plus the thread-distance metric over it.
//
// session_lineage records spawn edges between sessions. Deterministic edges
// (source != "heuristic") also build session_closure; heuristic candidates do NOT — a
// provenance-free MIN-depth closure would let a low-confidence guess silently shorten a
// trusted distance (Codex correction #9). Because the partial-unique index caps one
// non-heuristic parent per child, the deterministic graph is a forest, so the closure
// distance below equals the tree LCA formula. Closure is maintained incrementally in Go
// (no recursive CTE, and the cross-product is read into memory before writing to avoid
// the INSERT ... SELECT-from-same-table self-read hazard).

var (
	// ErrSelfEdge is returned when an edge's parent and child are the same session.
	ErrSelfEdge = errors.New("lineage: self-edge")
	// ErrCycle is returned when a deterministic edge would create a cycle (the child is
	// already an ancestor of the parent in the closure).
	ErrCycle = errors.New("lineage: edge would create a cycle")
	// ErrConflictingParent is returned when a second, different non-heuristic parent is
	// asserted for a child that already has a primary parent. Surfaced rather than
	// swallowed so conflicting-lineage data quality issues are visible.
	ErrConflictingParent = errors.New("lineage: child already has a different primary parent")
)

// AddLineageEdge records a spawn edge and, for deterministic edges, maintains the
// transitive closure. The whole operation is one transaction so the cycle/primary-child
// checks and the closure writes see a consistent snapshot. Lineage building runs in the
// single-threaded indexer; SQLite serializes any concurrent writers via busy_timeout.
func (d *DB) AddLineageEdge(ctx context.Context, e models.LineageEdge) error {
	if e.ParentSessionID == "" || e.ChildSessionID == "" {
		return fmt.Errorf("lineage: empty session id")
	}
	if e.ParentSessionID == e.ChildSessionID {
		return ErrSelfEdge
	}
	if e.Relation == "" {
		e.Relation = "spawn"
	}
	if e.Source == "" {
		e.Source = "native"
	}
	if e.Confidence == 0 {
		e.Confidence = 1.0
	}
	if e.EvidenceJSON == "" {
		e.EvidenceJSON = "{}"
	}
	deterministic := e.Source != "heuristic"

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	if deterministic {
		// Cycle guard: if the child can already reach the parent, this edge closes a loop.
		var x int
		err := tx.QueryRowContext(ctx,
			`SELECT 1 FROM session_closure WHERE ancestor = ? AND descendant = ?`,
			e.ChildSessionID, e.ParentSessionID).Scan(&x)
		if err == nil {
			return ErrCycle
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("cycle check: %w", err)
		}

		// Primary-child guard: the partial-unique index permits exactly one non-heuristic
		// row per child, so a child has at most one (parent, relation). Re-asserting the
		// same (parent, relation) is idempotent; a different parent OR a different relation
		// is a real data-quality conflict — surface it as a typed error rather than letting
		// the INSERT fail with an opaque UNIQUE constraint message.
		var existingParent, existingRelation string
		err = tx.QueryRowContext(ctx,
			`SELECT parent_session_id, relation FROM session_lineage WHERE child_session_id = ? AND source != 'heuristic' LIMIT 1`,
			e.ChildSessionID).Scan(&existingParent, &existingRelation)
		if err == nil && (existingParent != e.ParentSessionID || existingRelation != e.Relation) {
			return fmt.Errorf("%w: child %s already has primary %s/%s (new: %s/%s)",
				ErrConflictingParent, e.ChildSessionID, existingParent, existingRelation, e.ParentSessionID, e.Relation)
		}
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("primary-child check: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_lineage (parent_session_id, child_session_id, relation, source, spawn_event_id, lag_ms, confidence, evidence_json, trace_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(parent_session_id, child_session_id, relation, source) DO UPDATE SET
			spawn_event_id=excluded.spawn_event_id, lag_ms=excluded.lag_ms,
			confidence=excluded.confidence, evidence_json=excluded.evidence_json, trace_id=excluded.trace_id`,
		e.ParentSessionID, e.ChildSessionID, e.Relation, e.Source,
		e.SpawnEventID, e.LagMS, e.Confidence, e.EvidenceJSON, e.TraceID); err != nil {
		return fmt.Errorf("insert lineage: %w", err)
	}

	if deterministic {
		if err := buildClosureForEdge(ctx, tx, e); err != nil {
			return fmt.Errorf("build closure: %w", err)
		}
		if err := denormalizeChildLineage(ctx, tx, e); err != nil {
			return fmt.Errorf("denormalize child: %w", err)
		}
	}

	return tx.Commit()
}

type closureRow struct {
	id    string
	depth int
}

// buildClosureForEdge maintains the transitive closure when a deterministic edge
// parent->child is added. Reflexive (x,x,0) rows are ensured FIRST so the cross-product
// includes the edge itself and every (ancestor, descendant) pair it newly connects.
func buildClosureForEdge(ctx context.Context, tx *sql.Tx, e models.LineageEdge) error {
	for _, id := range []string{e.ParentSessionID, e.ChildSessionID} {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO session_closure (ancestor, descendant, depth, trace_id) VALUES (?, ?, 0, ?)
			 ON CONFLICT(ancestor, descendant) DO NOTHING`, id, id, e.TraceID); err != nil {
			return err
		}
	}

	// Read both sides fully into memory before writing — modernc.org/sqlite cannot
	// interleave an open cursor with writes on the same tx, and this also sidesteps the
	// INSERT...SELECT-from-the-same-table self-read hazard.
	ancestors, err := readClosure(ctx, tx, `SELECT ancestor, depth FROM session_closure WHERE descendant = ?`, e.ParentSessionID)
	if err != nil {
		return err
	}
	descendants, err := readClosure(ctx, tx, `SELECT descendant, depth FROM session_closure WHERE ancestor = ?`, e.ChildSessionID)
	if err != nil {
		return err
	}

	for _, a := range ancestors {
		for _, dd := range descendants {
			depth := a.depth + 1 + dd.depth
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO session_closure (ancestor, descendant, depth, trace_id) VALUES (?, ?, ?, ?)
				 ON CONFLICT(ancestor, descendant) DO UPDATE SET depth = MIN(depth, excluded.depth)`,
				a.id, dd.id, depth, e.TraceID); err != nil {
				return err
			}
		}
	}
	return nil
}

func readClosure(ctx context.Context, tx *sql.Tx, query, arg string) ([]closureRow, error) {
	rows, err := tx.QueryContext(ctx, query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []closureRow
	for rows.Next() {
		var r closureRow
		if err := rows.Scan(&r.id, &r.depth); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// denormalizeChildLineage writes best-effort lineage hints onto session rows. The closure
// table remains the source of truth. The parent/spawn hints belong to the direct child
// only. depth must be re-stamped for the child AND its whole subtree: prepending an
// ancestor above a node that already had descendants deepens every one of them, so a
// single-row update would leave the subtree stale on out-of-order edge arrival. Depth is
// projected from the closure (longest path to each node) in one statement.
func denormalizeChildLineage(ctx context.Context, tx *sql.Tx, e models.LineageEdge) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE sessions SET parent_session_id = ?, spawn_event_id = ?, spawn_kind = ? WHERE id = ?`,
		e.ParentSessionID, e.SpawnEventID, e.Relation, e.ChildSessionID); err != nil {
		return err
	}
	// The child's reflexive closure row makes it part of its own descendant set, so this
	// also re-stamps the child itself.
	_, err := tx.ExecContext(ctx,
		`UPDATE sessions SET depth = (SELECT COALESCE(MAX(depth), 0) FROM session_closure WHERE descendant = sessions.id)
		 WHERE id IN (SELECT descendant FROM session_closure WHERE ancestor = ?)`,
		e.ChildSessionID)
	return err
}

// ThreadDistance returns the tree distance between two sessions over the deterministic
// lineage forest: the minimum over shared ancestors of depth(anc,a)+depth(anc,b). On a
// tree this equals depth(a)+depth(b)-2*depth(LCA). related is false when the two sessions
// share no ancestor (including when either is absent from the closure). A session's
// distance to itself is 0 once it participates in any edge (it has a reflexive row).
func (d *DB) ThreadDistance(ctx context.Context, a, b string) (models.ThreadDistanceResult, error) {
	res := models.ThreadDistanceResult{SessionA: a, SessionB: b}
	var dist sql.NullInt64
	err := d.sql.QueryRowContext(ctx, `
		SELECT MIN(ca.depth + cb.depth)
		FROM session_closure ca
		JOIN session_closure cb ON ca.ancestor = cb.ancestor
		WHERE ca.descendant = ? AND cb.descendant = ?`, a, b).Scan(&dist)
	if err != nil && err != sql.ErrNoRows {
		return res, err
	}
	if dist.Valid {
		res.Distance = int(dist.Int64)
		res.Related = true
	}
	return res, nil
}

// Ancestors returns the proper ancestors of a session (nearest first).
func (d *DB) Ancestors(ctx context.Context, sessionID string) ([]models.ThreadDistanceResult, error) {
	return d.closureNeighbors(ctx,
		`SELECT ancestor, depth FROM session_closure WHERE descendant = ? AND ancestor != ? ORDER BY depth`,
		sessionID)
}

// Descendants returns the proper descendants of a session (nearest first).
func (d *DB) Descendants(ctx context.Context, sessionID string) ([]models.ThreadDistanceResult, error) {
	return d.closureNeighbors(ctx,
		`SELECT descendant, depth FROM session_closure WHERE ancestor = ? AND descendant != ? ORDER BY depth`,
		sessionID)
}

func (d *DB) closureNeighbors(ctx context.Context, query, sessionID string) ([]models.ThreadDistanceResult, error) {
	rows, err := d.sql.QueryContext(ctx, query, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.ThreadDistanceResult
	for rows.Next() {
		var id string
		var depth int
		if err := rows.Scan(&id, &depth); err != nil {
			return nil, err
		}
		out = append(out, models.ThreadDistanceResult{SessionA: sessionID, SessionB: id, Distance: depth, Related: true})
	}
	return out, rows.Err()
}

// LineageEdges returns every lineage edge touching a session (as parent or child),
// including heuristic candidates (distinguished by Source).
func (d *DB) LineageEdges(ctx context.Context, sessionID string) ([]models.LineageEdge, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT parent_session_id, child_session_id, relation, source, spawn_event_id, lag_ms, confidence, evidence_json, trace_id
		FROM session_lineage
		WHERE parent_session_id = ? OR child_session_id = ?
		ORDER BY source, confidence DESC`, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.LineageEdge
	for rows.Next() {
		var e models.LineageEdge
		if err := rows.Scan(&e.ParentSessionID, &e.ChildSessionID, &e.Relation, &e.Source,
			&e.SpawnEventID, &e.LagMS, &e.Confidence, &e.EvidenceJSON, &e.TraceID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
