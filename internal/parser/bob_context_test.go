package parser

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBobCLISourceIOPreservesCancellation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "tmp", "demo", "chats", "session-canceled.json")
	writeSourceFile(t, path, `{"sessionId":"source-task","messages":[{"type":"user","content":"Question"}]}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := parseBobSession(ctx, path, "local")
	require.ErrorIs(t, err, context.Canceled)
}

func TestBobSQLiteSourceIOPreservesCancellation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "db", bobDBName)
	require.NoError(t, writeBobSQLiteFixture(t.Context(), path))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	src := multiSessionSource{Root: root, Path: bobDBVirtualPath(path, "task-1"), Container: path, MemberID: "task-1"}
	_, err := bobDBParseMember(ctx, src, ParseRequest{})
	require.ErrorIs(t, err, context.Canceled)
	_, err = bobDBParseContainer(ctx, src, ParseRequest{})
	require.ErrorIs(t, err, context.Canceled)
	_, err = bobDBFingerprint(ctx, src)
	require.ErrorIs(t, err, context.Canceled)
	var published []multiSessionMatch
	err = bobDBDiscoverEach(ctx, root, func(match multiSessionMatch) error {
		published = append(published, match)
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, published)
}

func TestBobSQLiteStreamingDiscoveryStopsAtConsumerError(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "db", bobDBName)
	require.NoError(t, writeBobSQLiteFixture(t.Context(), path))
	stop := errors.New("consumer stopped")
	var discovered []string
	err := bobDBDiscoverEach(t.Context(), root, func(match multiSessionMatch) error {
		discovered = append(discovered, match.Path)
		return stop
	})
	require.ErrorIs(t, err, stop)
	assert.Equal(t, []string{bobDBVirtualPath(path, "task-1")}, discovered)
}
