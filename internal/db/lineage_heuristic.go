package db

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/nathanmauro/agent-observatory/internal/models"
)

// Cross-agent handoffs (e.g. Claude shelling out to Codex) carry no trace_id across the
// process boundary, so they can only be inferred. DeriveHeuristicLineage records such
// inferences as CANDIDATE edges (source="heuristic") in session_lineage. Per Codex
// correction #9 they never share a trace_id and never feed the deterministic closure —
// ThreadDistance is computed only over deterministic edges. Today's signal is shared
// project path + temporal nesting; stronger evidence (a parent tool_use literally
// launching the other agent) would raise confidence and is left as a follow-up.

const (
	heuristicWindow        = 10 * time.Minute // child must start within this of parent activity
	heuristicMaxCandidates = 10000            // bound the O(group^2) scan; log if hit
	heuristicRelation      = "handoff"
	heuristicSource        = "heuristic"
)

type heuristicSession struct {
	id          string
	agentID     string
	projectPath string
	started     time.Time
	updated     time.Time
}

// DeriveHeuristicLineage scans indexed sessions and records cross-agent handoff
// candidates. It is idempotent (edges upsert on their unique key) and returns the number
// of candidate edges written. Safe to run after each full index pass.
func (d *DB) DeriveHeuristicLineage(ctx context.Context) (int, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, agent_id, project_path, started_at, updated_at
		FROM sessions
		WHERE project_path != '' AND started_at != ''
		ORDER BY project_path, started_at`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	byProject := map[string][]heuristicSession{}
	for rows.Next() {
		var s heuristicSession
		var startedStr, updatedStr string
		if err := rows.Scan(&s.id, &s.agentID, &s.projectPath, &startedStr, &updatedStr); err != nil {
			return 0, err
		}
		s.started, _ = time.Parse(time.RFC3339, startedStr)
		s.updated, _ = time.Parse(time.RFC3339, updatedStr)
		if s.started.IsZero() {
			continue
		}
		if s.updated.Before(s.started) {
			s.updated = s.started
		}
		byProject[s.projectPath] = append(byProject[s.projectPath], s)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	var candidates []models.LineageEdge
	capped := false
	for _, group := range byProject {
		sort.Slice(group, func(i, j int) bool { return group[i].started.Before(group[j].started) })
		for i := 0; i < len(group) && !capped; i++ {
			parent := group[i]
			for j := i + 1; j < len(group); j++ {
				child := group[j]
				if child.agentID == parent.agentID { // cross-agent only
					continue
				}
				if !child.started.After(parent.started) { // strict direction, no ties
					continue
				}
				if child.started.After(parent.updated.Add(heuristicWindow)) {
					continue
				}
				candidates = append(candidates, models.LineageEdge{
					ParentSessionID: parent.id,
					ChildSessionID:  child.id,
					Relation:        heuristicRelation,
					Source:          heuristicSource,
					LagMS:           child.started.Sub(parent.started).Milliseconds(),
					Confidence:      handoffConfidence(parent, child),
					EvidenceJSON: fmt.Sprintf(
						`{"kind":"shared_cwd_temporal","project_path":%q,"parent_agent":%q,"child_agent":%q,"lag_ms":%d}`,
						parent.projectPath, parent.agentID, child.agentID, child.started.Sub(parent.started).Milliseconds()),
				})
				if len(candidates) >= heuristicMaxCandidates {
					capped = true
					break
				}
			}
		}
		if capped {
			break
		}
	}

	written := 0
	for _, c := range candidates {
		if err := d.AddLineageEdge(ctx, c); err != nil {
			return written, fmt.Errorf("add heuristic edge %s->%s: %w", c.ParentSessionID, c.ChildSessionID, err)
		}
		written++
	}
	if capped {
		// No silent caps: make the truncation visible rather than implying full coverage.
		return written, fmt.Errorf("heuristic lineage capped at %d candidates; some pairs were not evaluated", heuristicMaxCandidates)
	}
	return written, nil
}

// handoffConfidence is highest when the child starts while the parent is still active
// (nested execution, the classic "parent shells out and waits") and decays toward the
// edge of the window. Capped below 1.0 — these are inferences, not facts.
func handoffConfidence(parent, child heuristicSession) float64 {
	if !child.started.After(parent.updated) {
		return 0.8 // started within the parent's active span
	}
	overshoot := child.started.Sub(parent.updated)
	frac := float64(overshoot) / float64(heuristicWindow) // 0..1 past the active span
	conf := 0.8 - 0.6*frac
	if conf < 0.2 {
		conf = 0.2
	}
	return conf
}

// Spawn-proximity scoring constants. spawn_proximity fuses structural (thread-distance)
// and temporal closeness into a single 0..1 score, with a same-trace causal bonus.
const (
	proximityAlpha             = 1.0       // weight on structural thread-distance
	proximityBeta              = 0.5       // weight on temporal gap
	proximityTimeScale         = time.Hour // temporal gap is normalized against this
	proximitySameTraceBonus    = 0.25      // additive bonus when both share a trace_id
	proximityUnrelatedDistance = 10        // structural distance assumed when unrelated
)

// SpawnProximity returns a 0..1 closeness score between two sessions:
// 1 / (1 + alpha*thread_distance + beta*min(1, dt/T)), plus a same-trace bonus.
// Unrelated sessions get a large assumed distance so the score stays small but non-zero.
func (d *DB) SpawnProximity(ctx context.Context, a, b string) (float64, error) {
	td, err := d.ThreadDistance(ctx, a, b)
	if err != nil {
		return 0, err
	}
	startA, traceA, okA, err := d.sessionTiming(ctx, a)
	if err != nil {
		return 0, err
	}
	startB, traceB, okB, err := d.sessionTiming(ctx, b)
	if err != nil {
		return 0, err
	}

	dist := float64(proximityUnrelatedDistance)
	if td.Related {
		dist = float64(td.Distance)
	}

	dtFrac := 1.0
	if okA && okB && !startA.IsZero() && !startB.IsZero() {
		gap := startA.Sub(startB)
		if gap < 0 {
			gap = -gap
		}
		dtFrac = math.Min(1.0, float64(gap)/float64(proximityTimeScale))
	}

	score := 1.0 / (1.0 + proximityAlpha*dist + proximityBeta*dtFrac)
	if okA && okB && traceA != "" && traceA == traceB {
		score = math.Min(1.0, score+proximitySameTraceBonus)
	}
	return score, nil
}

func (d *DB) sessionTiming(ctx context.Context, id string) (time.Time, string, bool, error) {
	var startedStr, traceID string
	err := d.sql.QueryRowContext(ctx, `SELECT started_at, trace_id FROM sessions WHERE id = ?`, id).Scan(&startedStr, &traceID)
	if err == sql.ErrNoRows {
		return time.Time{}, "", false, nil
	}
	if err != nil {
		return time.Time{}, "", false, err
	}
	t, _ := time.Parse(time.RFC3339, startedStr)
	return t, traceID, true, nil
}
