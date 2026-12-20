package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/parser"
)

// Infinitary keeps its crewmate transcripts under a per-user application data
// folder on each platform, and the first mate's own turns in a sibling
// sessions root. The default roots must cover all three platforms so the same
// build finds the store wherever Infinitary runs.
func TestInfinitaryDefaultDirsPerPlatform(t *testing.T) {
	dir := setupTestEnv(t)
	home := canonicalTempDir(t)
	setTestHome(t, home)
	t.Chdir(home)
	writeConfig(t, dir, map[string]any{})

	cfg, err := LoadMinimal()
	require.NoError(t, err)

	// Crewmates nest one transcript per task under <crewmate-id>/sessions/;
	// the first mate writes its turns straight into its sessions root.
	roots := []struct {
		platform string
		rel      string
		nested   bool
	}{
		{"macos crewmates", "Library/Application Support/infinitary/crewmates", true},
		{"macos firstmate", "Library/Application Support/infinitary/firstmate/sessions", false},
		{"linux crewmates", ".config/infinitary/crewmates", true},
		{"linux firstmate", ".config/infinitary/firstmate/sessions", false},
		{"windows crewmates", "AppData/Roaming/infinitary/crewmates", true},
		{"windows firstmate", "AppData/Roaming/infinitary/firstmate/sessions", false},
	}
	want := make([]string, 0, len(roots))
	seeded := make([]string, 0, len(roots))
	for i, root := range roots {
		rootPath := filepath.Join(home, filepath.FromSlash(root.rel))
		want = append(want, rootPath)

		id := fmt.Sprintf("0199e4c2-0000-0000-0000-%012d", i+1)
		directory := rootPath
		if root.nested {
			directory = filepath.Join(rootPath, "3f9c2a7d", "sessions")
		}
		sessionPath := filepath.Join(directory,
			"2026-02-13T05-30-00-000Z_"+id+".jsonl")
		seeded = append(seeded, sessionPath)
		require.NoError(t, os.MkdirAll(filepath.Dir(sessionPath), 0o755))
		require.NoError(t, os.WriteFile(sessionPath, []byte(
			`{"type":"session","version":3,"id":"`+id+`",`+
				`"timestamp":"2026-02-13T05:30:00.000Z",`+
				`"cwd":"/Users/alice/code/infinitary-project"}`+"\n"), 0o600))
	}
	assert.Equal(t, want, cfg.ResolveDirs(parser.AgentInfinitary))

	provider, ok := parser.NewProvider(parser.AgentInfinitary, parser.ProviderConfig{
		Roots: cfg.ResolveDirs(parser.AgentInfinitary), Machine: "host-a",
	})
	require.True(t, ok)
	sources, err := provider.Discover(t.Context())
	require.NoError(t, err)
	require.Len(t, sources, len(roots))
	discovered := make([]string, 0, len(sources))
	for _, source := range sources {
		assert.Equal(t, parser.AgentInfinitary, source.Provider)
		discovered = append(discovered, source.DisplayPath)
	}
	assert.ElementsMatch(t, seeded, discovered)
}

func TestInfinitaryDirectoryOverrides(t *testing.T) {
	for _, tt := range []struct {
		name       string
		infinitary string
		configDirs []string
		want       string
	}{
		{name: "INFINITARY_DIR overrides defaults", infinitary: "transcripts", want: "transcripts"},
		{name: "config overrides defaults", configDirs: []string{"configured"}, want: "configured"},
		{name: "config clears defaults", configDirs: []string{}},
		{name: "INFINITARY_DIR overrides config", infinitary: "transcripts", configDirs: []string{"configured"}, want: "transcripts"},
		{name: "tilde directory", infinitary: "~/transcripts", want: "transcripts"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupTestEnv(t)
			home := canonicalTempDir(t)
			setTestHome(t, home)
			t.Chdir(home)
			t.Setenv("INFINITARY_DIR", tt.infinitary)
			settings := map[string]any{}
			if tt.configDirs != nil {
				settings["infinitary_dirs"] = tt.configDirs
			}
			writeConfig(t, dir, settings)

			cfg, err := LoadMinimal()
			require.NoError(t, err)
			if tt.want == "" {
				assert.Empty(t, cfg.ResolveDirs(parser.AgentInfinitary))
				return
			}
			root := filepath.Join(home, filepath.FromSlash(tt.want))
			assert.Equal(t, []string{root}, cfg.ResolveDirs(parser.AgentInfinitary))
		})
	}
}
