package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Infinitary runs a Pi-family agent loop, so each task transcript is Pi v3
// JSONL. Crewmates nest their transcripts under <crewmate-id>/sessions/ and
// the first mate keeps its own turns in a sibling sessions root, while the
// crewmate folders also hold staged runbook skills and task scratch files.
// Discovery therefore has to walk each crewmate folder and accept only files
// whose first line is a Pi session header.
func TestInfinitaryProviderDiscoversCrewmateAndFirstMateStores(t *testing.T) {
	root := t.TempDir()
	crewmatesRoot := filepath.Join(root, "crewmates")
	firstmateRoot := filepath.Join(root, "firstmate", "sessions")

	crewmateID := "3f9c2a7d"
	parentID := "0199e4c2-1111-2222-3333-444455556666"
	parentPath := filepath.Join(crewmatesRoot, crewmateID, "sessions",
		"2026-02-11T04-22-09-517Z_"+parentID+".jsonl")
	writeSourceFile(t, parentPath, strings.Join([]string{
		`{"type":"session","version":3,"id":"` + parentID + `","timestamp":"2026-02-11T04:22:09.517Z","cwd":"/Users/alice/code/infinitary-project"}`,
		`{"type":"model_change","id":"e1","parentId":null,"timestamp":"2026-02-11T04:22:09.526Z","provider":"fm-custom-a1b2c3","modelId":"glm-5-3"}`,
		`{"type":"thinking_level_change","id":"e2","parentId":"e1","timestamp":"2026-02-11T04:22:09.527Z","thinkingLevel":"high"}`,
		`{"type":"message","id":"e2s","parentId":"e2","timestamp":"2026-02-11T04:22:10.000Z","message":{"role":"system","content":[{"type":"text","text":"You are crewmate 3f9c2a7d on this task."}]}}`,
		`{"type":"message","id":"e3","parentId":"e2s","timestamp":"2026-02-11T04:22:10.084Z","message":{"role":"user","content":[{"type":"text","text":"Index the crewmate transcripts."}]}}`,
		`{"type":"message","id":"e4","parentId":"e3","timestamp":"2026-02-11T04:22:18.084Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Check the store layout first."},{"type":"text","text":"Reading the sessions root."},{"type":"toolCall","id":"call-1","name":"bash","arguments":{"command":"ls sessions"}}],"model":"glm-5-3","provider":"fm-custom-a1b2c3","stopReason":"toolUse","usage":{"input":9146,"output":425,"cacheRead":19456,"cacheWrite":null,"reasoning":352,"totalTokens":29027,"cost":null}}}`,
		`{"type":"message","id":"e5","parentId":"e4","timestamp":"2026-02-11T04:22:19.084Z","message":{"role":"toolResult","toolCallId":"call-1","toolName":"bash","content":[{"type":"text","text":"2026-02-11T04-22-09-517Z_0199e4c2.jsonl"}],"isError":false}}`,
		`{"type":"compaction","id":"e6","parentId":"e5","timestamp":"2026-02-11T04:22:22.084Z","summary":"Rolled-up context."}`,
		"",
	}, "\n"))

	firstmateID := "0188aa11-2222-3333-4444-555566667777"
	firstmatePath := filepath.Join(firstmateRoot,
		"2026-02-12T08-05-41-263Z_"+firstmateID+".jsonl")
	writeSourceFile(t, firstmatePath, strings.Join([]string{
		`{"type":"session","version":3,"id":"` + firstmateID + `","timestamp":"2026-02-12T08:05:41.263Z","cwd":"/Users/alice/code/firstmate-project"}`,
		`{"type":"message","id":"f1","parentId":null,"timestamp":"2026-02-12T08:05:42.016Z","message":{"role":"user","content":[{"type":"text","text":"Plan the next task."}]}}`,
		"",
	}, "\n"))

	// Not transcripts: a staged runbook skill and a task scratch file that
	// happen to sit under the crewmate folder.
	skillDir := filepath.Join(crewmatesRoot, crewmateID, "sessions", "staged",
		"5b1e77c0-4d2f-4a6b-8f0e-112233445566", "runbook-skills", "careful-change")
	writeSourceFile(t, filepath.Join(skillDir, "SKILL.md"), "# Careful change\n")
	writeSourceFile(t, filepath.Join(skillDir, "notes.jsonl"), `{"type":"message"}`+"\n")

	// A crewmate's task scratch folders sit beside its sessions folder. Nothing
	// there is a transcript, and a file named like one stays out of discovery,
	// including one beside the sessions folder where the descend rule cannot
	// help.
	scratchDir := filepath.Join(crewmatesRoot, crewmateID, "temp", "artifacts", "docker")
	writeSourceFile(t, filepath.Join(scratchDir, "copied-session.jsonl"), strings.Join([]string{
		`{"type":"session","version":3,"id":"0199e4c2-7777-8888-9999-000011112222","timestamp":"2026-02-14T00:00:00.000Z","cwd":"/workspace/code/infinitary-project"}`,
		"",
	}, "\n"))
	besideSessions := filepath.Join(crewmatesRoot, crewmateID, "copied-session.jsonl")
	writeSourceFile(t, besideSessions, strings.Join([]string{
		`{"type":"session","version":3,"id":"0199e4c2-aaaa-8888-9999-000011114444","timestamp":"2026-02-14T01:00:00.000Z","cwd":"/workspace/code/infinitary-project"}`,
		"",
	}, "\n"))

	provider, ok := NewProvider(AgentInfinitary, ProviderConfig{
		Roots:   []string{crewmatesRoot, firstmateRoot},
		Machine: "devbox",
	})
	require.True(t, ok)

	discovered, err := provider.Discover(t.Context())
	require.NoError(t, err)
	require.Len(t, discovered, 2)
	assert.ElementsMatch(t, []string{parentPath, firstmatePath},
		[]string{discovered[0].DisplayPath, discovered[1].DisplayPath})
	for _, source := range discovered {
		assert.Equal(t, AgentInfinitary, source.Provider)
	}

	plan, err := provider.WatchPlan(t.Context())
	require.NoError(t, err)
	require.Len(t, plan.Roots, 2)
	for _, watchRoot := range plan.Roots {
		assert.True(t, watchRoot.Recursive, watchRoot.Path)
	}

	// The watcher asks whether a changed path can be data before it schedules a
	// rescan, so scratch and staging paths have to answer no through the same
	// layout the discovery walk uses.
	assert.Equal(t, CapabilitySupported,
		provider.Capabilities().Source.ChangedPathRelevance)
	assert.Equal(t, ChangedPathNonData, infinitaryChangedPathRelevance(
		t, provider, crewmatesRoot, filepath.Join(scratchDir, "copied-session.jsonl"),
	))
	assert.Equal(t, ChangedPathNonData, infinitaryChangedPathRelevance(
		t, provider, crewmatesRoot, filepath.Join(skillDir, "notes.jsonl"),
	))
	assert.Equal(t, ChangedPathUnclassified, infinitaryChangedPathRelevance(
		t, provider, crewmatesRoot, parentPath,
	))
	assert.Equal(t, ChangedPathNonData, infinitaryChangedPathRelevance(
		t, provider, crewmatesRoot, besideSessions,
	))

	parentSource := discovered[0]
	if parentSource.DisplayPath != parentPath {
		parentSource = discovered[1]
	}
	outcome, err := provider.Parse(t.Context(), ParseRequest{Source: parentSource})
	require.NoError(t, err)
	require.True(t, outcome.ResultSetComplete)
	require.Len(t, outcome.Results, 1)

	sess := outcome.Results[0].Result.Session
	// The filename stem is the conversation ID Infinitary's own task history
	// records, so the same conversation joins across both stores.
	assert.Equal(t, "infinitary:2026-02-11T04-22-09-517Z_"+parentID, sess.ID)
	assert.Equal(t, AgentInfinitary, sess.Agent)
	assert.Equal(t, "infinitary_project", sess.Project)
	assert.Equal(t, parentPath, sess.File.Path)

	msgs := outcome.Results[0].Result.Messages
	require.GreaterOrEqual(t, len(msgs), 2)

	var assistant *ParsedMessage
	var toolResult *ParsedMessage
	for i := range msgs {
		// A compaction event is also an assistant-role row; the reply that
		// carried the tool call is the one this transcript is about. Tool
		// results arrive as user-role rows carrying the paired result.
		if msgs[i].Role == RoleAssistant && len(msgs[i].ToolCalls) > 0 {
			assistant = &msgs[i]
		}
		if len(msgs[i].ToolResults) > 0 {
			toolResult = &msgs[i]
		}
	}
	require.NotNil(t, assistant, "assistant message")
	assert.Equal(t, "glm-5-3", assistant.Model)
	assert.True(t, assistant.HasThinking)
	assert.Contains(t, assistant.ThinkingText, "Check the store layout first.")
	assert.Contains(t, assistant.Content, "Reading the sessions root.")
	require.Len(t, assistant.ToolCalls, 1)
	assert.Equal(t, "call-1", assistant.ToolCalls[0].ToolUseID)
	assert.Equal(t, "bash", assistant.ToolCalls[0].ToolName)
	assert.JSONEq(t,
		`{"input_tokens":9146,"output_tokens":425,`+
			`"cache_read_input_tokens":19456,"cache_creation_input_tokens":0}`,
		string(assistant.TokenUsage))

	require.NotNil(t, toolResult, "tool result message")
	require.Len(t, toolResult.ToolResults, 1)
	assert.Equal(t, "call-1", toolResult.ToolResults[0].ToolUseID)
	assert.Equal(t, "completed", toolResult.ToolResults[0].Status)
	assert.Contains(t, DecodeContent(toolResult.ToolResults[0].ContentRaw),
		"2026-02-11T04-22-09-517Z_0199e4c2.jsonl")

	var systemRow *ParsedMessage
	for i := range msgs {
		if msgs[i].Role == RoleSystem {
			systemRow = &msgs[i]
		}
	}
	require.NotNil(t, systemRow, "system message")
	assert.True(t, systemRow.IsSystem)
	assert.Equal(t, "e2s", msgs[1].SourceParentUUID)
	assert.Equal(t, "You are crewmate 3f9c2a7d on this task.", systemRow.Content)
}

// A crewmate's scratch folders hold links to files that are not transcripts and
// to targets that are gone. Discovery reads neither: the sessions folder is the
// only place a transcript lives, and links below a root are not followed.
func TestInfinitaryProviderIgnoresLinksBelowItsRoots(t *testing.T) {
	root := t.TempDir()
	crewmatesRoot := filepath.Join(root, "crewmates")
	crewmateID := "3f9c2a7d"

	// A dangling link in scratch would report the whole provider as incomplete
	// if discovery walked that folder.
	require.NoError(t, os.MkdirAll(filepath.Join(crewmatesRoot, crewmateID, "temp", "artifacts", "docker"), 0o755))
	softLink(t, filepath.Join(root, "missing-target"),
		filepath.Join(crewmatesRoot, crewmateID, "temp", "artifacts", "docker", "kafka-setup"))

	// A link inside the sessions folder that resolves to a scratch file is not
	// a transcript, even though its name and contents look like one.
	scratchTranscript := filepath.Join(crewmatesRoot, crewmateID, "temp", "copied-session.jsonl")
	writeSourceFile(t, scratchTranscript, strings.Join([]string{
		`{"type":"session","version":3,"id":"0199e4c2-7777-8888-9999-000011112222","timestamp":"2026-02-14T00:00:00.000Z","cwd":"/workspace/code/infinitary-project"}`,
		"",
	}, "\n"))
	softLink(t, scratchTranscript,
		filepath.Join(crewmatesRoot, crewmateID, "sessions", "2026-02-14T00-00-00-000Z_alias.jsonl"))

	// A crewmate whose sessions folder is itself a link into scratch holds no
	// transcripts, whatever the files inside look like.
	linkedID := "5c8d1e2f"
	linkedScratch := filepath.Join(crewmatesRoot, linkedID, "temp", "scratch-sessions")
	writeSourceFile(t, filepath.Join(linkedScratch, "2026-02-15T00-00-00-000Z_0199e4c2-8888-9999-000011113333.jsonl"),
		strings.Join([]string{
			`{"type":"session","version":3,"id":"0199e4c2-8888-9999-000011113333","timestamp":"2026-02-15T00:00:00.000Z","cwd":"/workspace/code/infinitary-project"}`,
			"",
		}, "\n"))
	softLink(t, linkedScratch, filepath.Join(crewmatesRoot, linkedID, "sessions"))

	provider, ok := NewProvider(AgentInfinitary, ProviderConfig{
		Roots:   []string{crewmatesRoot},
		Machine: "devbox",
	})
	require.True(t, ok)

	discovered, err := provider.Discover(t.Context())
	require.NoError(t, err)
	assert.Empty(t, discovered)

	// A watcher event and a stored path both name a transcript through that
	// linked sessions folder. Discovery refuses the folder, and so must they,
	// or a sync would read the scratch file the walk passed over.
	linkedTranscript := filepath.Join(crewmatesRoot, linkedID, "sessions",
		"2026-02-15T00-00-00-000Z_0199e4c2-8888-9999-000011113333.jsonl")
	assert.Equal(t, ChangedPathUnclassified,
		infinitaryChangedPathRelevance(t, provider, crewmatesRoot, linkedTranscript))
	found, foundOK, err := provider.FindSource(t.Context(), FindSourceRequest{
		StoredFilePath: linkedTranscript,
	})
	require.NoError(t, err)
	assert.False(t, foundOK, "a transcript behind a linked folder is not a source")
	assert.Equal(t, SourceRef{}, found)
	changed, err := provider.SourcesForChangedPath(t.Context(), ChangedPathRequest{
		Path:      linkedTranscript,
		WatchRoot: crewmatesRoot,
	})
	require.NoError(t, err)
	assert.Empty(t, changed, "a changed path behind a linked folder maps to no source")
}

// softLink creates a symbolic link, or skips the test where the platform or the
// account cannot create one. Only link coverage needs this; the rest of the
// provider's discovery runs everywhere.
func softLink(t *testing.T, target, link string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
}

// infinitaryChangedPathRelevance asks the provider, through the same capability
// gate the watcher uses, how a changed path below one of its roots reads.
func infinitaryChangedPathRelevance(
	t *testing.T, provider Provider, watchRoot, path string,
) ChangedPathRelevance {
	t.Helper()
	relevance, err := ResolveChangedPathRelevance(t.Context(), provider, ChangedPathRequest{
		Path:      path,
		WatchRoot: watchRoot,
	})
	require.NoError(t, err)
	return relevance
}

// A task transcript is timestamp-prefixed, so a lookup that arrives with only
// the header UUID must fall back to a header scan instead of a filename match.
func TestInfinitaryProviderFindsSourceByConversationOrHeaderID(t *testing.T) {
	root := t.TempDir()
	sessionID := "0199e4c2-aaaa-bbbb-cccc-ddddeeeeffff"
	sourcePath := filepath.Join(root, "crewmates", "3f9c2a7d", "sessions",
		"2026-02-13T05-30-00-000Z_"+sessionID+".jsonl")
	writeSourceFile(t, sourcePath, strings.Join([]string{
		`{"type":"session","version":3,"id":"` + sessionID + `","timestamp":"2026-02-13T05:30:00.000Z","cwd":"/Users/alice/code/infinitary-project"}`,
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-02-13T05:30:01.000Z","message":{"role":"user","content":[{"type":"text","text":"Summarize the diff."}]}}`,
		"",
	}, "\n"))

	provider, ok := NewProvider(AgentInfinitary, ProviderConfig{
		Roots:   []string{filepath.Join(root, "crewmates")},
		Machine: "devbox",
	})
	require.True(t, ok)

	for _, id := range []string{sessionID, "2026-02-13T05-30-00-000Z_" + sessionID} {
		t.Run(id, func(t *testing.T) {
			found, ok, err := provider.FindSource(t.Context(), FindSourceRequest{
				RawSessionID: "infinitary:" + id,
			})
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, sourcePath, found.DisplayPath)
		})
	}
}

// Infinitary keeps transcripts in two layouts below a root it is given: one
// crewmate below a crewmates folder, inside that crewmate's sessions folder, or
// directly inside a sessions folder. Every other path below the root is staging
// or scratch, and a root that holds the whole store reads both layouts.
func TestInfinitaryLayoutAcceptsOnlyTranscriptPaths(t *testing.T) {
	storeRoot := filepath.Join(string(filepath.Separator), "store")
	crewmatesRoot := filepath.Join(storeRoot, "crewmates")
	sessionsRoot := filepath.Join(storeRoot, "firstmate", "sessions")
	crewmate := filepath.Join(crewmatesRoot, "3f9c2a7d")

	cases := []struct {
		name string
		root string
		path string
		want bool
	}{
		{
			"crewmate transcript", crewmatesRoot,
			filepath.Join(crewmate, "sessions", "2026-02-11T04-22-09-517Z_0a7e4b21.jsonl"), true,
		},
		{
			"first mate transcript", sessionsRoot,
			filepath.Join(sessionsRoot, "2026-02-12T08-05-41-263Z_0188aa11.jsonl"), true,
		},
		{
			"store root crewmate", storeRoot,
			filepath.Join(crewmate, "sessions", "2026-02-11T04-22-09-517Z_0a7e4b21.jsonl"), true,
		},
		{
			"store root first mate", storeRoot,
			filepath.Join(sessionsRoot, "2026-02-12T08-05-41-263Z_0188aa11.jsonl"), true,
		},
		{
			"beside the sessions folder", crewmatesRoot,
			filepath.Join(crewmate, "copied-session.jsonl"), false,
		},
		{
			// A crewmates root holds crewmate folders, so a transcript directly
			// in it and a folder named sessions beside them are not layouts.
			"at the crewmates root", crewmatesRoot,
			filepath.Join(crewmatesRoot, "2026-02-11T04-22-09-517Z_0a7e4b21.jsonl"), false,
		},
		{
			"sessions folder at the crewmates root", crewmatesRoot,
			filepath.Join(crewmatesRoot, "sessions", "2026-02-11T04-22-09-517Z_0a7e4b21.jsonl"), false,
		},
		{
			"crewmates root file under the application folder", storeRoot,
			filepath.Join(crewmatesRoot, "2026-02-11T04-22-09-517Z_0a7e4b21.jsonl"), false,
		},
		{
			"scratch file under the application folder", storeRoot,
			filepath.Join(storeRoot, "temp", "copied-session.jsonl"), false,
		},
		{
			"scratch folder", crewmatesRoot,
			filepath.Join(crewmate, "temp", "copied-session.jsonl"), false,
		},
		{
			"staged skill", crewmatesRoot,
			filepath.Join(crewmate, "sessions", "staged", "9f0c", "notes.jsonl"), false,
		},
		{
			"staged skill on a sessions root", sessionsRoot,
			filepath.Join(sessionsRoot, "staged", "9f0c", "notes.jsonl"), false,
		},
		{
			"outside the root", crewmatesRoot,
			filepath.Join(storeRoot, "other", "sessions", "x.jsonl"), false,
		},
		{
			"traversal", crewmatesRoot,
			crewmatesRoot + "/../other/sessions/x.jsonl", false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isInfinitarySourcePath(tc.root, tc.path))
			if tc.want {
				dir := filepath.Dir(tc.path)
				if dir != tc.root {
					rel, err := filepath.Rel(tc.root, dir)
					require.NoError(t, err)
					parts := strings.Split(rel, string(filepath.Separator))
					assert.True(t, isInfinitaryDescendPath(tc.root, dir),
						"discovery must walk %s", rel)
					for i := 1; i < len(parts); i++ {
						ancestor := filepath.Join(append([]string{tc.root}, parts[:i]...)...)
						assert.True(t, isInfinitaryDescendPath(tc.root, ancestor),
							"discovery must walk %s", ancestor)
					}
				}
			}
		})
	}

	// Scratch folders beside a crewmate's sessions folder are never walked.
	assert.False(t, isInfinitaryDescendPath(crewmatesRoot, filepath.Join(crewmate, "temp")))
	assert.False(t, isInfinitaryDescendPath(crewmatesRoot, filepath.Join(crewmate, "worktrees")))
	assert.False(t, isInfinitaryDescendPath(crewmatesRoot,
		filepath.Join(crewmate, "sessions", "staged")))
}
