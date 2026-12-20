package sync_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/sync"
)

// Infinitary keeps one Pi v3 transcript per task under
// <crewmate-id>/sessions/ and the first mate's own turns in a sibling sessions
// root. Syncing either root twice must index each transcript once, name the
// project from the transcript's cwd, and keep the recorded token usage.
func TestBobAndInfinitarySyncPreservesSeparateSessions(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	root := t.TempDir()
	crewmatesRoot := filepath.Join(root, "crewmates")
	firstmateRoot := filepath.Join(root, "firstmate", "sessions")

	crewmateID := "3f9c2a7d"
	parentID := "0199e4c2-1111-2222-3333-444455556666"
	crewmatePath := filepath.Join(crewmatesRoot, crewmateID, "sessions",
		"2026-02-11T04-22-09-517Z_"+parentID+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(crewmatePath), 0o755))
	require.NoError(t, os.WriteFile(crewmatePath, []byte(strings.Join([]string{
		`{"type":"session","version":3,"id":"` + parentID + `","timestamp":"2026-02-11T04:22:09.517Z","cwd":"/Users/alice/code/infinitary-project"}`,
		`{"type":"model_change","id":"e1","parentId":null,"timestamp":"2026-02-11T04:22:09.526Z","provider":"fm-custom-a1b2c3","modelId":"glm-5-3"}`,
		`{"type":"message","id":"e2","parentId":"e1","timestamp":"2026-02-11T04:22:10.000Z","message":{"role":"system","content":[{"type":"text","text":"You are crewmate 3f9c2a7d on this task."}]}}`,
		`{"type":"message","id":"e2u","parentId":"e2","timestamp":"2026-02-11T04:22:10.084Z","message":{"role":"user","content":[{"type":"text","text":"Index the crewmate transcripts."}]}}`,
		`{"type":"message","id":"e3","parentId":"e2u","timestamp":"2026-02-11T04:22:18.084Z","message":{"role":"assistant","content":[{"type":"text","text":"Reading the sessions root."},{"type":"toolCall","id":"call-1","name":"bash","arguments":{"command":"ls sessions"}}],"model":"glm-5-3","provider":"fm-custom-a1b2c3","usage":{"input":9146,"output":425,"cacheRead":19456,"cacheWrite":5120}}}`,
		`{"type":"message","id":"e4","parentId":"e3","timestamp":"2026-02-11T04:22:19.084Z","message":{"role":"toolResult","toolCallId":"call-1","toolName":"bash","content":[{"type":"text","text":"one transcript"}],"isError":false}}`,
		"",
	}, "\n")), 0o644))

	firstmateID := "0188aa11-2222-3333-4444-555566667777"
	firstmatePath := filepath.Join(firstmateRoot,
		"2026-02-12T08-05-41-263Z_"+firstmateID+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(firstmatePath), 0o755))
	require.NoError(t, os.WriteFile(firstmatePath, []byte(strings.Join([]string{
		`{"type":"session","version":3,"id":"` + firstmateID + `","timestamp":"2026-02-12T08:05:41.263Z","cwd":"/Users/alice/code/firstmate-project"}`,
		`{"type":"message","id":"f1","parentId":null,"timestamp":"2026-02-12T08:05:42.016Z","message":{"role":"user","content":[{"type":"text","text":"Plan the next task."}]}}`,
		"",
	}, "\n")), 0o644))

	// A staged runbook skill lives beside the transcripts and is not a session.
	skillPath := filepath.Join(crewmatesRoot, crewmateID, "staged", "9f0c",
		"runbook-skills", "careful-change", "notes.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(skillPath), 0o755))
	require.NoError(t, os.WriteFile(skillPath, []byte(`{"type":"message"}`+"\n"), 0o644))

	// The combined build must keep indexing the existing Bob format into the same archive.
	bobRoot := filepath.Join(root, "bob")
	bobPath := filepath.Join(bobRoot, "tmp", "demo", "chats", "session-snapshot-a.json")
	bobBody, err := os.ReadFile(filepath.Join("..", "parser", "testdata", "data-version-corpus", "bob", "tmp", "demo", "chats", "session-snapshot-a.json"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(bobPath), 0o755))
	require.NoError(t, os.WriteFile(bobPath, bobBody, 0o644))

	database := dbtest.OpenTestDB(t)
	engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{
			parser.AgentInfinitary: {crewmatesRoot, firstmateRoot},
			parser.AgentBob:        {bobRoot},
		},
		Machine: "local",
	})

	t.Cleanup(engine.Close)

	crewmateSessionID := "infinitary:2026-02-11T04-22-09-517Z_" + parentID
	firstmateSessionID := "infinitary:2026-02-12T08-05-41-263Z_" + firstmateID
	for range 2 {
		stats := engine.SyncAll(t.Context(), nil)
		require.Equal(t, 0, stats.Failed)
		require.Equal(t, 1, countAgentSessions(t, database, "bob"))
		bobMessages, err := database.GetAllMessages(t.Context(), "bob:session-snapshot-a")
		require.NoError(t, err)
		require.NotEmpty(t, bobMessages)
		assert.Equal(t, "Inspect fixture.txt", bobMessages[0].Content)
		require.Equal(t, 2, countAgentSessions(t, database, string(parser.AgentInfinitary)))
		require.Equal(t, 0, countAgentSessions(t, database, string(parser.AgentPi)))

		sess, err := database.GetSession(t.Context(), crewmateSessionID)
		require.NoError(t, err)
		require.NotNil(t, sess)
		assert.Equal(t, string(parser.AgentInfinitary), sess.Agent)
		assert.Equal(t, "infinitary_project", sess.Project)
		assert.Equal(t, 425, sess.TotalOutputTokens)

		var tokenUsage string
		err = database.Reader().QueryRow(t.Context(),
			`SELECT token_usage FROM messages WHERE session_id = ? AND role = 'assistant'`,
			crewmateSessionID,
		).Scan(&tokenUsage)
		require.NoError(t, err)
		assert.JSONEq(t,
			`{"input_tokens":9146,"output_tokens":425,`+
				`"cache_read_input_tokens":19456,"cache_creation_input_tokens":5120}`,
			tokenUsage)
		assertToolCallCount(t, database, crewmateSessionID, 1)

		// The producer's system row is part of the role contract, so it is
		// indexed with its text rather than dropped on the way in.
		var systemContent string
		err = database.Reader().QueryRow(t.Context(),
			`SELECT content FROM messages WHERE session_id = ? AND role = 'system'`,
			crewmateSessionID,
		).Scan(&systemContent)
		require.NoError(t, err)
		assert.Equal(t, "You are crewmate 3f9c2a7d on this task.", systemContent)

		// This provider family records usage on each message, and the usage
		// report reads those rows, so the model and all four counters have to
		// survive a second sync as one row rather than disappearing or
		// duplicating. No session-level usage record is written for the family,
		// and a later change must not start double-counting by adding one.
		usage := readInfinitaryUsageRows(t, database, crewmateSessionID)
		require.Len(t, usage, 1)
		assert.Equal(t, "glm-5-3", usage[0].model)
		assert.Equal(t, 9146, usage[0].input)
		assert.Equal(t, 425, usage[0].output)
		assert.Equal(t, 5120, usage[0].cacheCreation)
		assert.Equal(t, 19456, usage[0].cacheRead)

		var sessionUsageEvents int
		err = database.Reader().QueryRow(t.Context(),
			`SELECT COUNT(*) FROM usage_events WHERE session_id = ?`,
			crewmateSessionID,
		).Scan(&sessionUsageEvents)
		require.NoError(t, err)
		assert.Equal(t, 0, sessionUsageEvents)
	}

	var firstmateSess struct {
		Project string
	}
	err = database.Reader().QueryRow(t.Context(),
		"SELECT project FROM sessions WHERE id = ?",
		firstmateSessionID,
	).Scan(&firstmateSess.Project)
	require.NoError(t, err)
	assert.Equal(t, "firstmate_project", firstmateSess.Project)

	var storedPaths []string
	rows, err := database.Reader().Query(t.Context(),
		"SELECT file_path FROM sessions WHERE agent = ? ORDER BY file_path",
		string(parser.AgentInfinitary),
	)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var path string
		require.NoError(t, rows.Scan(&path))
		storedPaths = append(storedPaths, path)
	}
	require.NoError(t, rows.Err())
	assert.ElementsMatch(t, []string{crewmatePath, firstmatePath}, storedPaths)
}

// infinitaryUsageRow is the per-message usage this provider family records.
type infinitaryUsageRow struct {
	model                    string
	input, output            int
	cacheCreation, cacheRead int
}

// readInfinitaryUsageRows reads the usage rows the usage report prices for one
// session.
func readInfinitaryUsageRows(t *testing.T, database *db.DB, sessionID string) []infinitaryUsageRow {
	t.Helper()
	rows, err := database.Reader().Query(t.Context(),
		`SELECT model,
		        COALESCE(json_extract(token_usage, '$.input_tokens'), 0),
		        COALESCE(json_extract(token_usage, '$.output_tokens'), 0),
		        COALESCE(json_extract(token_usage, '$.cache_creation_input_tokens'), 0),
		        COALESCE(json_extract(token_usage, '$.cache_read_input_tokens'), 0)
		 FROM messages WHERE session_id = ? AND role = 'assistant'
		   AND token_usage != ''`, sessionID,
	)
	require.NoError(t, err)
	defer func() { assert.NoError(t, rows.Close()) }()
	var usage []infinitaryUsageRow
	for rows.Next() {
		var row infinitaryUsageRow
		require.NoError(t, rows.Scan(&row.model, &row.input, &row.output,
			&row.cacheCreation, &row.cacheRead))
		usage = append(usage, row)
	}
	require.NoError(t, rows.Err())
	return usage
}
