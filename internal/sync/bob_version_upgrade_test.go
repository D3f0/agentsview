package sync_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/sync"
)

func TestBobVersionUpgradeReparsesUnchangedTask(t *testing.T) {
	for _, previousVersion := range []int{169, 186, 197} {
		t.Run(strconv.Itoa(previousVersion), func(t *testing.T) {
			testBobVersionUpgradeReparsesUnchangedTask(t, previousVersion)
		})
	}
}

func testBobVersionUpgradeReparsesUnchangedTask(t *testing.T, previousVersion int) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "db", "bob.db")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	producer, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	_, err = producer.ExecContext(t.Context(), `
		CREATE TABLE tasks (id TEXT PRIMARY KEY, project_id TEXT, directory TEXT,
			title TEXT, env TEXT, costs TEXT, created_at INTEGER, updated_at INTEGER);
		CREATE TABLE messages (id TEXT PRIMARY KEY, task_id TEXT, role TEXT,
			data TEXT, created_at INTEGER);
		INSERT INTO tasks VALUES ('upgrade-task','demo','/workspace/demo','Review',
			'{}','{"cost":0.25,"contextTokens":1234}',1794262558000,1794262560000);
		INSERT INTO messages VALUES ('user','upgrade-task','user',
			'{"role":"user","content":"Explain the parser."}',1794262558000);
		INSERT INTO messages VALUES ('assistant','upgrade-task','assistant',
			'{"role":"assistant","content":"It reads tasks.","reasoning":"Inspect the schema.","_meta":{"spend":{"cost":0.25,"contextTokens":1234}}}',1794262560000);
	`)
	require.NoError(t, err)
	require.NoError(t, producer.Close())
	producerBefore, err := os.ReadFile(path)
	require.NoError(t, err)
	infoBefore, err := os.Stat(path)
	require.NoError(t, err)
	archivePath := filepath.Join(t.TempDir(), "archive.db")
	database, err := db.OpenIsolated(t.Context(), archivePath)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, database.Close()) })
	engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentBob: {root}},
		Machine:   "local", DisableFilesystemProjectDiscovery: true,
	})
	t.Cleanup(engine.Close)
	require.Equal(t, 1, engine.SyncAll(t.Context(), nil).Synced)
	engine.Close()
	const sessionID = "bob:upgrade-task"
	before, err := database.GetSession(t.Context(), sessionID)
	require.NoError(t, err)
	require.NotNil(t, before)
	require.NoError(t, database.Update(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE messages SET thinking_text = '',
			has_thinking = 0, context_tokens = 0, has_context_tokens = 0,
			content = CASE WHEN ordinal = 1 THEN 'It reads tasks.' ELSE content END,
			dialogue_text = NULL WHERE session_id = ?`, sessionID)
		return err
	}))
	require.NoError(t, database.SetSessionDataVersion(t.Context(), sessionID, previousVersion))
	require.NoError(t, database.Update(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), fmt.Sprintf("PRAGMA user_version = %d", previousVersion))
		return err
	}))
	require.NoError(t, database.Close())
	reopened, err := db.OpenIsolated(t.Context(), archivePath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	engine = sync.NewEngine(t.Context(), reopened, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentBob: {root}},
		Machine:   "local", DisableFilesystemProjectDiscovery: true,
	})
	t.Cleanup(engine.Close)
	assert.False(t, reopened.NeedsResync())
	assert.Equal(t, previousVersion, reopened.GetSessionDataVersion(t.Context(), sessionID))
	stats := engine.SyncAll(t.Context(), nil)
	assert.Equal(t, 1, stats.Synced)
	assert.Zero(t, stats.Failed)
	messages, err := reopened.GetAllMessages(t.Context(), sessionID)
	require.NoError(t, err)
	require.Len(t, messages, 2)
	assert.Equal(t, "Inspect the schema.", messages[1].ThinkingText)
	assert.Equal(t, 1234, messages[1].ContextTokens)
	assert.Equal(t, "[Thinking]\nInspect the schema.\n[/Thinking]\nIt reads tasks.", messages[1].Content)
	assert.Equal(t, new("It reads tasks."), messages[1].DialogueText)
	assert.Equal(t, 198, reopened.GetSessionDataVersion(t.Context(), sessionID))
	after, err := reopened.GetSession(t.Context(), sessionID)
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Equal(t, before.ID, after.ID)
	assert.Equal(t, before.FilePath, after.FilePath)
	assert.Equal(t, db.CurrentDataVersion(), after.DataVersion)
	assert.Equal(t, before.SourceSessionID, after.SourceSessionID)
	assert.Equal(t, "upgrade-task", after.SourceSessionID)
	producerAfter, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, producerBefore, producerAfter)
	infoAfter, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, infoBefore.ModTime(), infoAfter.ModTime())
	assert.Zero(t, engine.SyncAll(t.Context(), nil).Synced)
}

// Donor archives already at 186 missed upstream's model normalization, and a
// fork's 169 could miss Harness source IDs. Reopening either must reparse the
// unchanged readable sources, not mark their old output current.
func TestBob198UpgradeRepairsReadableCollisionSources(t *testing.T) {
	for _, previousVersion := range []int{169, 186, 197} {
		t.Run(strconv.Itoa(previousVersion), func(t *testing.T) {
			testBob198UpgradeRepairsReadableCollisionSources(t, previousVersion)
		})
	}
}

func testBob198UpgradeRepairsReadableCollisionSources(t *testing.T, previousVersion int) {
	t.Helper()
	ctx := t.Context()
	const agyID = "cccccccc-dddd-eeee-ffff-000000000000"
	corpusBytes, err := os.ReadFile(filepath.Join("..", "parser", "testdata", "data-version-corpus", "antigravity-cli", "conversations", agyID+".db"))
	require.NoError(t, err)
	roots := map[parser.AgentType][]string{}
	sourceBytes := map[string][]byte{}
	for _, agent := range []parser.AgentType{parser.AgentAntigravity, parser.AgentAntigravityCLI} {
		root := t.TempDir()
		path := filepath.Join(root, "conversations", agyID+".db")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, corpusBytes, 0o600))
		roots[agent] = []string{root}
		sourceBytes[path] = corpusBytes
	}
	harnessRoot := t.TempDir()
	harnessPath := harnessSyncWriteLog(t, harnessRoot, "collision", map[string]any{"version": 4, "isSeeded": false}, harnessSyncCompleteTurn("Harness answer"))
	roots[parser.AgentDeepSeekHarness] = []string{harnessRoot}
	sourceBytes[harnessPath], err = os.ReadFile(harnessPath)
	require.NoError(t, err)
	cfg := sync.EngineConfig{AgentDirs: roots, Machine: "local", DisableFilesystemProjectDiscovery: true}
	archivePath := filepath.Join(t.TempDir(), "archive.db")
	database, err := db.OpenIsolated(ctx, archivePath)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, database.Close()) })
	engine := sync.NewEngine(ctx, database, cfg)
	t.Cleanup(engine.Close)
	require.Equal(t, 3, engine.SyncAll(ctx, nil).Synced)
	engine.Close()
	ids := []string{"antigravity:" + agyID, "antigravity-cli:" + agyID, "deepseek-harness:collision"}
	before := make(map[string]*db.Session, len(ids))
	beforeMessages := make(map[string][]db.Message, len(ids))
	for _, id := range ids {
		before[id], err = database.GetSessionFull(ctx, id)
		require.NoError(t, err)
		require.NotNil(t, before[id])
		beforeMessages[id], err = database.GetAllMessages(ctx, id)
		require.NoError(t, err)
		require.NotEmpty(t, beforeMessages[id])
		_, err = database.PinMessage(ctx, id, beforeMessages[id][0].ID, new("Keep this prompt"))
		require.NoError(t, err)
		require.NoError(t, database.RenameSession(ctx, id, new("Saved collision session")))
		_, err = database.SetSessionLabels(ctx, id, []string{"retained"})
		require.NoError(t, err)
		require.NoError(t, database.SetSessionDataVersion(ctx, id, previousVersion))
	}
	require.NoError(t, database.Update(ctx, func(tx *sql.Tx) error {
		for _, id := range ids[:2] {
			_, err := tx.ExecContext(ctx, `UPDATE messages SET model = CASE ordinal WHEN 1 THEN 'Gemini 4 Neon (High)' WHEN 3 THEN 'Gemini 4 Neon (Low)' ELSE model END, reasoning_effort = '' WHERE session_id = ?`, id)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE usage_events SET model = CASE WHEN input_tokens = 2400 THEN 'Gemini 4 Neon (High)' ELSE 'Gemini 4 Neon (Low)' END WHERE session_id = ?`, id)
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET source_uuid = '' WHERE session_id = ?`, ids[2]); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", previousVersion))
		return err
	}))
	require.NoError(t, database.Close())
	waiting, fullRebuild, schemaRepair, err := db.ArchiveResyncState(ctx, archivePath)
	require.NoError(t, err)
	assert.True(t, waiting)
	assert.False(t, fullRebuild)
	assert.False(t, schemaRepair)
	reopened, err := db.OpenIsolated(ctx, archivePath)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, reopened.Close()) })
	for _, id := range ids {
		assert.Equal(t, previousVersion, reopened.GetSessionDataVersion(ctx, id))
	}
	upgraded := sync.NewEngine(ctx, reopened, cfg)
	t.Cleanup(upgraded.Close)
	stats := upgraded.SyncAll(ctx, nil)
	assert.Equal(t, 3, stats.Synced)
	assert.Zero(t, stats.Failed)
	for _, id := range ids {
		after, err := reopened.GetSessionFull(ctx, id)
		require.NoError(t, err)
		require.NotNil(t, after)
		assert.Equal(t, id, after.ID)
		assert.Equal(t, before[id].SourceSessionID, after.SourceSessionID)
		assert.Equal(t, before[id].FilePath, after.FilePath)
		assert.Equal(t, before[id].FileHash, after.FileHash)
		assert.Equal(t, before[id].FileSize, after.FileSize)
		assert.Equal(t, before[id].FileMtime, after.FileMtime)
		assert.Equal(t, new("Saved collision session"), after.DisplayName)
		assert.Equal(t, []string{"retained"}, after.Labels)
		assert.Equal(t, 198, after.DataVersion)
		messages, err := reopened.GetAllMessages(ctx, id)
		require.NoError(t, err)
		require.Len(t, messages, len(beforeMessages[id]))
		for index := range messages {
			assert.Equal(t, beforeMessages[id][index].ID, messages[index].ID)
		}
		pins, err := reopened.ListPinnedMessages(ctx, id, "")
		require.NoError(t, err)
		require.Len(t, pins, 1)
		assert.Equal(t, messages[0].ID, pins[0].MessageID)
		assert.Equal(t, new("Keep this prompt"), pins[0].Note)
		if id == ids[2] {
			require.Len(t, messages, 2)
			assert.Equal(t, "user", messages[0].SourceUUID)
			assert.Equal(t, "assistant", messages[1].SourceUUID)
			assert.Equal(t, "Harness answer", messages[1].Content)
		} else {
			require.Len(t, messages, 4)
			assert.Equal(t, "gemini-4-neon", messages[1].Model)
			assert.Equal(t, "high", messages[1].ReasoningEffort)
			assert.Equal(t, "gemini-4-neon", messages[3].Model)
			assert.Equal(t, "low", messages[3].ReasoningEffort)
		}
	}
	for _, agent := range []string{"antigravity", "antigravity-cli"} {
		usage, err := reopened.GetDailyUsage(ctx, db.UsageFilter{Agent: agent, Timezone: "UTC"})
		require.NoError(t, err)
		require.Len(t, usage.Daily, 1)
		require.Len(t, usage.Daily[0].ModelBreakdowns, 1)
		assert.Equal(t, "gemini-4-neon", usage.Daily[0].ModelBreakdowns[0].ModelName)
		assert.Equal(t, 3600, usage.Daily[0].ModelBreakdowns[0].InputTokens)
		assert.Equal(t, 270, usage.Daily[0].ModelBreakdowns[0].OutputTokens)
	}
	for path, original := range sourceBytes {
		unchanged, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, original, unchanged, "upgrades must not write producer inputs")
	}
	waiting, fullRebuild, schemaRepair, err = db.ArchiveResyncState(ctx, archivePath)
	require.NoError(t, err)
	assert.False(t, waiting)
	assert.False(t, fullRebuild)
	assert.False(t, schemaRepair)
	assert.Zero(t, upgraded.SyncAll(ctx, nil).Synced)
}
