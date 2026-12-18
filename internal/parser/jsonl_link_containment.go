package parser

import (
	"context"
	"os"
	"path/filepath"
)

// pathBelowRootLinkFree reports whether every folder between root and path is a
// real folder. Discovery refuses to walk a linked folder, so a path handed in
// later, changed or stored, answers the same way here: one reached through a
// link is not a source this set reads.
func (s JSONLSourceSet) pathBelowRootLinkFree(
	ctx context.Context, root, path string,
) (bool, error) {
	if s.options.FollowSymlinkDirs {
		return true, nil
	}
	for parent := filepath.Dir(path); !samePath(root, parent) && pathUnderRoot(root, parent); parent = filepath.Dir(parent) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		info, err := os.Lstat(parent)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
	}
	return true, nil
}

// scopedPathInfo describes the transcript at path only when its folders are
// link-free, the same rule the walk applies. A path behind a linked folder is
// reported as absent rather than followed.
func (s JSONLSourceSet) scopedPathInfo(ctx context.Context, root, path string) (os.FileInfo, error) {
	if samePath(root, path) {
		return os.Stat(path)
	}
	linkFree, err := s.pathBelowRootLinkFree(ctx, root, path)
	if err != nil {
		return nil, err
	}
	if !linkFree {
		return nil, nil
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return info, err
	}
	if !s.options.FollowSymlinkDirs && (!s.options.FollowSymlinkFiles || !s.matchesExtension(path)) {
		return nil, nil
	}
	info, err = os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() && !s.options.FollowSymlinkDirs || !info.IsDir() && !s.options.FollowSymlinkFiles {
		return nil, nil
	}
	return info, nil
}
