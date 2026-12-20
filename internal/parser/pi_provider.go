package parser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var _ Provider = (*piProvider)(nil)

type piProviderFactory struct {
	def AgentDef
}

func newPiProviderFactory(def AgentDef) ProviderFactory {
	return piProviderFactory{def: cloneAgentDef(def)}
}

func (f piProviderFactory) Definition() AgentDef {
	return cloneAgentDef(f.def)
}

func (f piProviderFactory) Capabilities() Capabilities {
	return piProviderCapabilities(f.def.Type)
}

func (f piProviderFactory) NewProvider(cfg ProviderConfig) Provider {
	cfg = cfg.Clone()
	return &piProvider{
		Def:     cloneAgentDef(f.def),
		Caps:    piProviderCapabilities(f.def.Type),
		Config:  cfg,
		sources: newPiSourceSet(f.def.Type, cfg.Roots),
	}
}

type piProvider struct {
	ProviderBase
	sources JSONLSourceSet
}

func (p *piProvider) Discover(ctx context.Context) ([]SourceRef, error) {
	sources, err := p.sources.Discover(ctx)
	if err != nil {
		return nil, err
	}
	return p.filterDiscoveredSources(sources), nil
}

func (p *piProvider) DiscoverEach(ctx context.Context, yield func(SourceRef) error) error {
	return p.sources.DiscoverEach(ctx, func(source SourceRef) error {
		src, ok := source.Opaque.(JSONLSource)
		if !ok || !IsPiSessionFile(src.Path) {
			return nil
		}
		return yield(source)
	})
}

func (p *piProvider) DiscoverScopesEach(ctx context.Context, scopes []ReconciliationScope, yield func(SourceRef) error) error {
	return p.sources.DiscoverScopesEach(ctx, scopes, func(source SourceRef) error {
		src, ok := source.Opaque.(JSONLSource)
		if !ok || !IsPiSessionFile(src.Path) {
			return nil
		}
		return yield(source)
	})
}

func (p *piProvider) WatchPlan(ctx context.Context) (WatchPlan, error) {
	return p.sources.WatchPlan(ctx)
}

func (p *piProvider) ChangedPathRelevance(
	ctx context.Context,
	req ChangedPathRequest,
) (ChangedPathRelevance, error) {
	if err := ctx.Err(); err != nil {
		return ChangedPathUnclassified, err
	}
	excluded := false
	for _, root := range p.sources.roots {
		if req.WatchRoot != "" && !samePath(root, filepath.Clean(req.WatchRoot)) {
			continue
		}
		if !p.sources.pathAllowedByRoot(root, req.Path) {
			continue
		}
		if p.sources.sourcePathAllowedByDescendPath(root, req.Path) {
			// A folder a scan would walk says nothing about the file itself: a
			// JSONL the layout does not read is scratch beside a sessions
			// folder, and answering unclassified would schedule a full scan
			// for every write to it.
			if p.Def.Type != AgentInfinitary || !strings.HasSuffix(req.Path, ".jsonl") ||
				p.sources.pathIncluded(root, req.Path) {
				return ChangedPathUnclassified, nil
			}
		}
		excluded = true
	}
	if excluded {
		return ChangedPathNonData, nil
	}
	return ChangedPathUnclassified, nil
}

func (p *piProvider) SourcesForChangedPath(
	ctx context.Context,
	req ChangedPathRequest,
) ([]SourceRef, error) {
	sources, err := p.sources.SourcesForChangedPath(ctx, req)
	if err != nil || len(sources) == 0 {
		return sources, err
	}
	if jsonlMissingPathFallbackAllowed(req) {
		return sources, nil
	}
	return p.filterDiscoveredSources(sources), nil
}

func (p *piProvider) FindSource(
	ctx context.Context,
	req FindSourceRequest,
) (SourceRef, bool, error) {
	if err := ctx.Err(); err != nil {
		return SourceRef{}, false, err
	}
	req = ProviderFindRequestWithRawSessionID(p.Def, req)
	for _, path := range []string{
		req.StoredFilePath,
		req.FingerprintKey,
	} {
		if path == "" {
			continue
		}
		if source, ok, err := p.sources.sourceForPath(ctx, path); err != nil {
			return SourceRef{}, false, err
		} else if ok {
			if p.Def.Type != AgentPrimeAgent || req.RawSessionID == "" {
				return source, true, nil
			}
			src, isJSONL := source.Opaque.(JSONLSource)
			if !isJSONL {
				continue
			}
			headerID, valid := piSessionHeaderID(ctx, src.Path)
			if valid && (headerID == req.RawSessionID ||
				(headerID == "" &&
					piSessionIDFromPath("", src.Path) == req.RawSessionID)) {
				return source, true, nil
			}
		}
	}
	if req.RawSessionID == "" || !IsValidSessionID(req.RawSessionID) {
		return SourceRef{}, false, nil
	}
	if p.Def.Type == AgentPrimeAgent {
		return p.sourceForPrimeSessionID(ctx, req.RawSessionID)
	}
	if p.Def.Type == AgentOMP {
		return p.sourceForHeaderSessionID(ctx, req.RawSessionID)
	}
	for _, root := range p.Config.Roots {
		source, ok, err := p.sourceForSessionID(ctx, root, req.RawSessionID)
		if err != nil || ok {
			return source, ok, err
		}
	}
	// Native Pi, OMO, StepCode, Direct API, and Infinitary default filenames are
	// timestamp-prefixed, so a bare header UUID lookup finds nothing by
	// filename. Fall back to scanning session headers only after the
	// filename/directory lookup misses, so files with no header still
	// resolve by their filename-derived identity.
	if p.Def.Type == AgentPi || p.Def.Type == AgentOMO ||
		p.Def.Type == AgentStepCode ||
		p.Def.Type == AgentDirectAPI || p.Def.Type == AgentInfinitary {
		return p.sourceForHeaderSessionID(ctx, req.RawSessionID)
	}
	return SourceRef{}, false, nil
}

func (p *piProvider) sourceForPrimeSessionID(
	ctx context.Context,
	sessionID string,
) (SourceRef, bool, error) {
	for _, root := range p.Config.Roots {
		direct := filepath.Join(root, sessionID+".jsonl")
		source, ok, err := p.sources.sourceForPath(ctx, direct)
		if err != nil {
			return SourceRef{}, false, err
		}
		if !ok {
			continue
		}
		src, ok := source.Opaque.(JSONLSource)
		if !ok {
			continue
		}
		headerID, valid := piSessionHeaderID(ctx, src.Path)
		if valid && (headerID == "" || headerID == sessionID) {
			return source, true, nil
		}
	}
	return p.sourceForHeaderSessionID(ctx, sessionID)
}

func (p *piProvider) sourceForSessionID(
	ctx context.Context,
	root string,
	sessionID string,
) (SourceRef, bool, error) {
	direct := filepath.Join(root, sessionID+".jsonl")
	if source, ok, err := p.sources.sourceForPath(ctx, direct); err != nil || ok {
		return source, ok, err
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return SourceRef{}, false, nil //nolint:nilerr // Unavailable optional discovery roots have no matching source.
	}
	target := sessionID + ".jsonl"
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return SourceRef{}, false, err
		}
		if !isDirOrSymlink(entry, root) {
			continue
		}
		candidate := filepath.Join(root, entry.Name(), target)
		source, ok, err := p.sources.sourceForPath(ctx, candidate)
		if err != nil {
			return SourceRef{}, false, err
		}
		if ok {
			return source, true, nil
		}
	}
	return SourceRef{}, false, nil
}

func (p *piProvider) sourceForHeaderSessionID(
	ctx context.Context,
	sessionID string,
) (SourceRef, bool, error) {
	sources, err := p.sources.Discover(ctx)
	if err != nil {
		return SourceRef{}, false, err
	}
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return SourceRef{}, false, err
		}
		src, ok := source.Opaque.(JSONLSource)
		if !ok {
			continue
		}
		headerID, ok := piSessionHeaderID(ctx, src.Path)
		if !ok {
			continue
		}
		if headerID == sessionID ||
			((headerID == "" || p.Def.Type == AgentInfinitary) && piSessionIDFromPath("", src.Path) == sessionID) {
			return source, true, nil
		}
	}
	return SourceRef{}, false, nil
}

func (p *piProvider) Fingerprint(
	ctx context.Context,
	source SourceRef,
) (SourceFingerprint, error) {
	return p.sources.Fingerprint(ctx, source)
}

func (p *piProvider) Parse(
	ctx context.Context,
	req ParseRequest,
) (ParseOutcome, error) {
	if err := ctx.Err(); err != nil {
		return ParseOutcome{}, err
	}
	path, ok, err := p.sources.pathFromSource(ctx, req.Source)
	if err != nil {
		return ParseOutcome{}, err
	}
	if !ok {
		return ParseOutcome{}, errors.New("pi source path unavailable")
	}
	machine := firstNonEmptyJSONLString(req.Machine, p.Config.Machine)
	var resolver func(string) (string, bool)
	if req.StoredPathResolver != nil {
		// Stored parents can carry a bare recorded path (hosted raw replay) or
		// a machine-qualified path (legacy remote imports); try both.
		resolver = func(stored string) (string, bool) {
			if local, ok := req.StoredPathResolver(stored); ok {
				return local, true
			}
			return req.StoredPathResolver(machine + ":" + stored)
		}
	}
	sess, msgs, err := parsePiLikeSessionContext(
		ctx, path, req.Source.ProjectHint, machine, p.Def.Type, p.Def.IDPrefix,
		p.parentHeaderLookup(ctx, resolver), resolver,
	)
	if err != nil {
		// Hosted raw capture uploads physical .jsonl files without header filtering,
		// so non-session or malformed files skip cleanly during materialized replay.
		if errors.Is(err, errNotPiSession) && p.Config.StableSourceSnapshots && p.Config.PathRewriter != nil {
			return ParseOutcome{
				ResultSetComplete: true,
				SkipReason:        SkipNoSession,
			}, nil
		}
		return ParseOutcome{}, err
	}
	if sess == nil {
		return ParseOutcome{
			ResultSetComplete: true,
			SkipReason:        SkipNoSession,
		}, nil
	}
	if req.Fingerprint.Hash != "" {
		sess.File.Hash = req.Fingerprint.Hash
	}
	return ParseOutcome{
		Results: []ParseResultOutcome{{
			Result: ParseResult{
				Session:  *sess,
				Messages: msgs,
			},
			DataVersion: DataVersionCurrent,
		}},
		ResultSetComplete: true,
		ForceReplace:      p.Def.Type == AgentPrimeAgent,
	}, nil
}

func (p *piProvider) filterDiscoveredSources(sources []SourceRef) []SourceRef {
	filtered := sources[:0]
	for _, source := range sources {
		src, ok := source.Opaque.(JSONLSource)
		if !ok || !IsPiSessionFile(src.Path) {
			continue
		}
		filtered = append(filtered, source)
	}
	return filtered
}

func newPiSourceSet(agent AgentType, roots []string) JSONLSourceSet {
	// Prime Agent writes current sessions directly under its flat sessions
	// root. Its producer migrates the older per-project layout before normal
	// session listing, so discovery mirrors the current persisted boundary.
	if agent == AgentPrimeAgent {
		return NewJSONLSourceSet(agent, roots,
			WithFollowSymlinkFiles(),
			WithIncludePath(isPiSourcePath),
			WithProjectHint(func(root, path string) string { return "" }),
			WithSessionIDFromPath(piSessionIDFromPath),
			WithContentHashing(),
		)
	}

	// Pi's native session-dir override writes transcripts directly into the
	// chosen directory, and default homes group them by project. The
	// pi-subagents extension nests subagent runs several levels below the
	// project directory, so transcript depth is not capped. OMO, StepCode,
	// and Direct API reuse Pi's JSONL format and layout, so they share the set.
	if agent == AgentPi || agent == AgentOMO || agent == AgentStepCode ||
		agent == AgentDirectAPI {
		return NewJSONLSourceSet(agent, roots,
			WithRecursive(),
			WithSymlinkFollowing(),
			WithDescendPath(func(_, path string) bool {
				return filepath.Base(path) != "subagent-artifacts"
			}),
			WithIncludePath(isPiSourcePathAtAnyDepth),
			WithProjectHint(func(root, path string) string { return "" }),
			WithSessionIDFromPath(piSessionIDFromPath),
			WithContentHashing(),
		)
	}

	// Infinitary writes one transcript per task inside a crewmate's sessions
	// folder and the first mate's turns inside a sessions root; the scratch and
	// staging folders beside them hold links, so only those two layouts are read.
	if agent == AgentInfinitary {
		return NewJSONLSourceSet(agent, roots,
			WithRecursive(),
			WithDescendPath(isInfinitaryDescendPath),
			WithIncludePath(isInfinitarySourcePath),
			WithProjectHint(func(root, path string) string { return "" }),
			WithSessionIDFromPath(piSessionIDFromPath),
			WithContentHashing(),
		)
	}

	// OMP nests subagent transcripts one directory deeper than the main
	// session (<project>/<session>/<agent>.jsonl), so it cannot use the
	// strict two-segment DirectoryJSONLSourceSet layout the other pi-family
	// agents rely on. It gets a recursive set that accepts any nested .jsonl.
	if agent == AgentOMP {
		return NewJSONLSourceSet(agent, roots,
			WithRecursive(),
			WithSymlinkFollowing(),
			WithIncludePath(isOMPSourcePath),
			WithProjectHint(func(root, path string) string { return "" }),
			WithSessionIDFromPath(piSessionIDFromPath),
			WithContentHashing(),
		)
	}
	return NewDirectoryJSONLSourceSet(agent, roots,
		WithSymlinkFollowing(),
		WithIncludePath(isPiSourcePath),
		WithProjectHint(func(root, path string) string { return "" }),
		// Pi/OMP persisted a full-file content hash (file_hash) in the legacy
		// per-agent parse. Without this the provider fingerprint hash is empty
		// and a resync clears the stored file_hash to NULL.
		WithSessionIDFromPath(piSessionIDFromPath),
		WithContentHashing(),
	).JSONLSourceSet
}

func isPiSourcePath(root, path string) bool {
	return strings.HasSuffix(filepath.Base(path), ".jsonl")
}

// isPiSourcePathAtAnyDepth accepts a Pi transcript anywhere under a configured
// sessions root: directly inside it (the native session-dir override), one
// project directory down (default homes), or deeper, where pi-subagents keeps
// each run's child session under the parent transcript's name
// (<project>/<parent>/<runId>/run-N/session.jsonl). A delegated child can
// spawn its own children, so the depth is not capped; only empty and traversal
// segments are rejected. IsPiSessionFile still filters the file contents, so a
// nested .jsonl that is not a Pi session is not indexed.
func isPiSourcePathAtAnyDepth(root, path string) bool {
	if !isPiSourcePath(root, path) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// infinitaryRootKind names the three folders Infinitary can be configured with.
// Each reads one layout, so a stray file at a crewmates root and a folder named
// sessions beside it stay out instead of passing for a transcript.
type infinitaryRootKind int

const (
	infinitaryCrewmatesRoot infinitaryRootKind = iota
	infinitarySessionsRoot
	infinitaryStoreRoot
)

func infinitaryRootOf(root string) infinitaryRootKind {
	switch filepath.Base(filepath.Clean(root)) {
	case "crewmates":
		return infinitaryCrewmatesRoot
	case "sessions":
		return infinitarySessionsRoot
	}
	return infinitaryStoreRoot
}

// infinitarySegments splits a path below a configured root into its segments.
// A path outside the root reports none.
func infinitarySegments(root, path string) (parts []string, ok bool) {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return []string{}, false
	}
	return strings.Split(rel, string(filepath.Separator)), true
}

// isInfinitarySourcePath accepts the two transcript layouts Infinitary writes,
// read against the root that holds them: <crewmate>/sessions/<transcript> under
// a crewmates root, <transcript> under a sessions root, and both of those under
// the application folder, below its crewmates and firstmate folders. Staged
// runbook skills and scratch files sit elsewhere below those roots. A transcript
// behind a linked folder is refused by the source set, as the walk refuses it.
func isInfinitarySourcePath(root, path string) bool {
	if !strings.HasSuffix(path, ".jsonl") {
		return false
	}
	parts, ok := infinitarySegments(root, path)
	if !ok {
		return false
	}
	dir := parts[:len(parts)-1]
	switch infinitaryRootOf(root) {
	case infinitaryCrewmatesRoot:
		return len(dir) == 2 && dir[1] == "sessions"
	case infinitarySessionsRoot:
		return len(dir) == 0
	case infinitaryStoreRoot:
		return len(dir) == 2 && dir[0] == "firstmate" && dir[1] == "sessions" ||
			len(dir) == 3 && dir[0] == "crewmates" && dir[2] == "sessions"
	}
	return false
}

// isInfinitaryDescendPath keeps the walk on the folders that hold transcripts:
// a crewmate folder and its sessions folder, or the two roots below the
// application folder. Deeper lies scratch and staging.
func isInfinitaryDescendPath(root, path string) bool {
	parts, ok := infinitarySegments(root, path)
	if !ok {
		return false
	}
	switch infinitaryRootOf(root) {
	case infinitaryCrewmatesRoot:
		return len(parts) <= 1 || len(parts) == 2 && parts[1] == "sessions"
	case infinitarySessionsRoot:
		return false
	case infinitaryStoreRoot:
		switch {
		case len(parts) == 1:
			return parts[0] == "crewmates" || parts[0] == "firstmate"
		case len(parts) == 2:
			return parts[0] == "crewmates" || parts[1] == "sessions"
		case len(parts) == 3:
			return parts[0] == "crewmates" && parts[2] == "sessions"
		}
	}
	return false
}

// isOMPSourcePath accepts OMP transcripts at the main-session depth
// (<project>/<session>.jsonl) and at any deeper subagent depth
// (<project>/<session>/<agent>.jsonl and further nesting). Non-.jsonl
// companions (.md, .bash.log) and root-level files are rejected.
func isOMPSourcePath(root, path string) bool {
	if !strings.HasSuffix(filepath.Base(path), ".jsonl") {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func piSessionIDFromPath(root, path string) string {
	if !isPiSourcePath(root, path) {
		return ""
	}
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}

func piProviderCapabilities(agent AgentType) Capabilities {
	caps := Capabilities{
		Source: jsonlFileProviderSourceCapabilities(),
		Content: ContentCapabilities{
			FirstMessage:         CapabilitySupported,
			SessionName:          CapabilitySupported,
			Cwd:                  CapabilitySupported,
			Relationships:        CapabilitySupported,
			Thinking:             CapabilitySupported,
			ToolCalls:            CapabilitySupported,
			ToolResults:          CapabilitySupported,
			PerMessageTokenUsage: CapabilitySupported,
			Model:                CapabilitySupported,
		},
	}
	if IsPiRawCaptureAgent(agent) {
		caps.RawCapture = RawCaptureCapabilities{
			Support: CapabilitySupported,
			Shape:   RawCaptureShapeFiles,
			Append:  RawCaptureAppendMany,
		}
	}
	caps.Source.StreamingDiscovery = CapabilitySupported
	if agent == AgentPi || agent == AgentOMO || agent == AgentStepCode ||
		agent == AgentInfinitary {
		caps.Source.ChangedPathRelevance = CapabilitySupported
	}
	if agent == AgentPrimeAgent {
		caps.Source.ForceReplaceOnParse = CapabilitySupported
	}
	return withPollMetadataScan(caps)
}
