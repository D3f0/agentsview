package sync_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/sync"
)

const piToolResultsSessionID = "pi:21b6a8d4-b230-4477-aa64-18e191c9c742"

func writePiToolResultsSession(t *testing.T) (sync.EngineConfig, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "2025-01-01T10-00-00-000Z_21b6a8d4-b230-4477-aa64-18e191c9c742.jsonl")
	dbtest.WriteTestFile(t, path, []byte(`{"type":"session","version":3,"id":"21b6a8d4-b230-4477-aa64-18e191c9c742","timestamp":"2025-01-01T10:00:00.000Z","cwd":"/workspace/docs"}
{"type":"message","id":"a1b2c3d4","parentId":null,"timestamp":"2025-01-01T10:00:01.000Z","message":{"role":"user","content":"Check which documentation files are available."}}
{"type":"message","id":"b2c3d4e5","parentId":"a1b2c3d4","timestamp":"2025-01-01T10:00:02.000Z","message":{"role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"toolCall","id":"call-1","name":"read","arguments":{"path":"README.md"}},{"type":"toolCall","id":"call-2","name":"read","arguments":{"path":"CONTRIBUTING.md"}}]}}
{"type":"message","id":"c3d4e5f6","parentId":"b2c3d4e5","timestamp":"2025-01-01T10:00:03.000Z","message":{"role":"toolResult","toolCallId":"call-2","toolName":"read","content":[{"type":"text","text":"CONTRIBUTING.md not found"}],"isError":true}}
{"type":"message","id":"d4e5f6a7","parentId":"c3d4e5f6","timestamp":"2025-01-01T10:00:04.000Z","message":{"role":"toolResult","toolCallId":"call-1","toolName":"read","content":[{"type":"text","text":"# Project guide"}],"isError":false}}
`))
	return sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentPi: {root}},
		Machine:   "local",
	}, path
}

// A paired Pi v3 result belongs to the matching archived tool call,
// not to a new user turn. The two results arrive in reverse call order.
func TestPiPairedToolResultsReachArchive(t *testing.T) {
	config, _ := writePiToolResultsSession(t)
	database := dbtest.OpenTestDB(t)
	engine := sync.NewEngine(t.Context(), database, config)
	defer engine.Close()
	require.Equal(t, 1, engine.SyncAll(t.Context(), nil).Synced)

	messages := fetchMessages(t, database, piToolResultsSessionID)
	require.Len(t, messages, 2)
	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "assistant", messages[1].Role)
	calls := messages[1].ToolCalls
	require.Len(t, calls, 2)
	for i, want := range []struct{ id, status, content, timestamp string }{
		{"call-1", "completed", "# Project guide", "2025-01-01T10:00:04Z"},
		{"call-2", "errored", "CONTRIBUTING.md not found", "2025-01-01T10:00:03Z"},
	} {
		call := calls[i]
		assert.Equal(t, want.id, call.ToolUseID)
		assert.Equal(t, want.content, call.ResultContent)
		require.Len(t, call.ResultEvents, 1, "paired Pi tool result must be stored as one event")
		event := call.ResultEvents[0]
		assert.Equal(t, want.id, event.ToolUseID)
		assert.Equal(t, "tool_result", event.Source)
		assert.Equal(t, want.status, event.Status)
		assert.Equal(t, want.content, event.Content)
		assert.Equal(t, want.timestamp, event.Timestamp)
		t.Logf("Archive tool history: %s %s %s %s %q", event.ToolUseID, event.Source, event.Status, event.Timestamp, event.Content)
	}
}

// An unchanged transcript must gain its result rows in place when an
// archive without the rows upgrades, without changing the session identity.
func TestPiToolResultsUpgradeReparsesUnchangedSource(t *testing.T) {
	config, sourcePath := writePiToolResultsSession(t)
	archivePath := filepath.Join(t.TempDir(), "archive.db")
	database := dbtest.OpenTestDBAt(t, archivePath)
	engine := sync.NewEngine(t.Context(), database, config)
	stats := engine.SyncAll(t.Context(), nil)
	engine.Close()
	require.Equal(t, 1, stats.Synced)
	beforeHash, ok := database.GetSessionFileHash(t.Context(), piToolResultsSessionID)
	require.True(t, ok)
	require.NotEmpty(t, beforeHash)

	// Model version 146: the source hash and call summaries existed, but the
	// paired results were not stored as events.
	require.NoError(t, database.Update(t.Context(), func(tx *sql.Tx) error {
		return modelPiArchiveWithoutResultEvents(t.Context(), tx, piToolResultsSessionID)
	}))
	require.NoError(t, database.Close())

	reopened := dbtest.OpenTestDBAt(t, archivePath)
	upgraded := sync.NewEngine(t.Context(), reopened, config)
	defer upgraded.Close()
	require.Equal(t, 1, upgraded.SyncAll(t.Context(), nil).Synced, "unchanged Pi source must be reparsed")
	page, err := reopened.ListSessions(t.Context(), db.SessionFilter{Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Sessions, 1)
	assert.Equal(t, piToolResultsSessionID, page.Sessions[0].ID)
	session, err := reopened.GetSessionFull(t.Context(), piToolResultsSessionID)
	require.NoError(t, err)
	require.NotNil(t, session.FilePath)
	assert.Equal(t, sourcePath, *session.FilePath)
	afterHash, ok := reopened.GetSessionFileHash(t.Context(), piToolResultsSessionID)
	require.True(t, ok)
	assert.Equal(t, beforeHash, afterHash)
	assert.Equal(t, db.CurrentDataVersion(), reopened.GetSessionDataVersion(t.Context(), piToolResultsSessionID))
	assert.Zero(t, upgraded.SyncAll(t.Context(), nil).Synced)
	var count int
	require.NoError(t, reopened.Reader().QueryRowContext(t.Context(),
		"SELECT COUNT(*) FROM tool_result_events WHERE session_id = ?", piToolResultsSessionID).Scan(&count))
	assert.Equal(t, 2, count)
	t.Logf("Unchanged source upgraded in place: one session, %d stored result rows after a second sync", count)
}

func modelPiArchiveWithoutResultEvents(ctx context.Context, tx *sql.Tx, sessionID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE tool_calls SET result_content = (
		SELECT event.content FROM tool_result_events event
		WHERE event.session_id = tool_calls.session_id AND event.tool_use_id = tool_calls.tool_use_id
	) WHERE session_id = ?`, sessionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM tool_result_events WHERE session_id = ?", sessionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data_version = 146 WHERE id = ?", sessionID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "PRAGMA user_version = 146")
	return err
}
