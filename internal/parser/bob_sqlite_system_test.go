package parser

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBobProviderRetainsSQLiteSystemInstructions(t *testing.T) {
	for _, fixture := range []struct {
		name, columnRole, payload string
	}{
		{"column system role", "system", `{"content":"Follow the project instructions."}`},
		{"payload system overrides user", "user", `{"role":"system","content":"Follow the project instructions."}`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "db", bobDBName)
			require.NoError(t, writeBobSQLiteFixture(t.Context(), path))
			producer, err := sql.Open("sqlite3", path)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, producer.Close()) })
			_, err = producer.ExecContext(t.Context(), `INSERT INTO messages
				(id, task_id, role, data, created_at) VALUES (?, ?, ?, ?, ?)`,
				"system-instruction", "task-1", fixture.columnRole, fixture.payload, 1785767435001)
			require.NoError(t, err)

			provider, ok := NewProvider(AgentBob, ProviderConfig{Roots: []string{root}})
			require.True(t, ok)
			sources, err := provider.Discover(t.Context())
			require.NoError(t, err)
			require.Len(t, sources, 1)
			outcome, err := provider.Parse(t.Context(), ParseRequest{Source: sources[0]})
			require.NoError(t, err)
			require.Len(t, outcome.Results, 1)
			result := outcome.Results[0].Result
			assert.Equal(t, 3, result.Session.MessageCount)
			assert.Equal(t, 1, result.Session.UserMessageCount)
			assert.Equal(t, "How are the UI components built?", result.Session.FirstMessage)
			require.Len(t, result.Messages, 3)
			instruction := result.Messages[0]
			assert.Equal(t, "system-instruction", instruction.SourceUUID)
			assert.Equal(t, RoleSystem, instruction.Role)
			assert.Equal(t, "Follow the project instructions.", instruction.Content)
			assert.Equal(t, int64(1785767435001), instruction.Timestamp.UnixMilli())
			assert.True(t, instruction.IsSystem)
			require.NotNil(t, instruction.DialogueText)
			assert.Empty(t, *instruction.DialogueText)
			assert.Equal(t, RoleUser, result.Messages[1].Role)
			assert.Equal(t, RoleAssistant, result.Messages[2].Role)
		})
	}
}
