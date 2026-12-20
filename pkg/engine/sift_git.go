// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/worktree"
)

func (w *Workspace) siftCreateWorktree(ref string) (worktree.Worktree, error) {
	w.siftWorktreeMu.Lock()
	defer w.siftWorktreeMu.Unlock()
	return worktree.Create(w.Dir(), worktree.NewName("si-"), ref)
}

func (w *Workspace) siftRemoveWorktree(wtPath string, deleteBranch bool) {
	if wtPath == "" {
		return
	}
	w.siftWorktreeMu.Lock()
	defer w.siftWorktreeMu.Unlock()
	name := filepath.Base(wtPath)
	_ = worktree.SettleWithOptions(w.Dir(), name, worktree.SettleOptions{
		Force:             true,
		DeleteBranch:      deleteBranch,
		ForceDeleteBranch: deleteBranch,
	})
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func gitShowFile(ctx context.Context, dir, spec string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "show", spec)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Output()
}

func gitChangedPaths(ctx context.Context, dir string) ([]string, error) {
	out, err := gitOutput(ctx, dir, "-c", "core.quotepath=false", "status", "--porcelain", "-uall")
	if err != nil {
		return nil, err
	}
	var changed []string
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) < 4 {
			continue
		}
		p := strings.TrimSpace(line[3:])
		if _, after, ok := strings.Cut(p, " -> "); ok {
			p = after
		}
		p = strings.Trim(p, `"`)
		if p != "" {
			changed = append(changed, filepath.ToSlash(p))
		}
	}
	return changed, nil
}

func gitRejectWorktreeSymlinks(dir string, paths []string) error {
	for _, rel := range paths {
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("sift: symlink %q (mode 120000) is forbidden", rel)
		}
	}
	return nil
}

func gitCommitPaths(ctx context.Context, dir string, paths []string, msg string) error {
	args := append([]string{"add", "--"}, paths...)
	if _, err := gitOutput(ctx, dir, args...); err != nil {
		return err
	}
	lsArgs := append([]string{"ls-files", "-s", "--"}, paths...)
	lsOut, err := gitOutput(ctx, dir, lsArgs...)
	if err != nil {
		return err
	}
	if err := sift.ValidateGitIndexEntries(lsOut); err != nil {
		return err
	}
	_, err = gitOutput(ctx, dir, "-c", "user.name=Blitz SIFT", "-c", "user.email=sift@blitz.local", "commit", "-m", msg)
	return err
}

func collectApplyChanges(ctx context.Context, dir, branch string) ([]string, map[string]bool, error) {
	rawOut, err := gitOutput(ctx, dir, "-c", "core.quotepath=false", "diff", "--raw", "--no-renames", "HEAD..."+branch)
	if err != nil {
		return nil, nil, fmt.Errorf("diffing %s: %w", branch, err)
	}
	if err := sift.ValidateGitDiffRaw(rawOut); err != nil {
		return nil, nil, err
	}
	var changed []string
	deleted := map[string]bool{}
	for line := range strings.SplitSeq(rawOut, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, ":") {
			continue
		}
		meta, pathPart, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		p := strings.Trim(strings.TrimSpace(pathPart), `"`)
		if p == "" {
			continue
		}
		changed = append(changed, p)
		fields := strings.Fields(strings.TrimPrefix(meta, ":"))
		if len(fields) >= 5 && fields[4] == "D" {
			deleted[p] = true
		}
	}
	return changed, deleted, nil
}

func applyBranchFiles(
	ctx context.Context,
	rootDir, branch string,
	changed []string,
	deleted map[string]bool,
	showFn func(context.Context, string, string) ([]byte, error),
) error {
	targets := make([]string, len(changed))
	for i, rel := range changed {
		dst, err := resolveSafeApplyPath(rootDir, rel)
		if err != nil {
			return err
		}
		targets[i] = dst
	}
	for i, rel := range changed {
		dst := targets[i]
		if deleted[rel] {
			if _, statErr := os.Lstat(dst); statErr == nil {
				if rmErr := os.Remove(dst); rmErr != nil {
					return rmErr
				}
			}
			continue
		}
		content, showErr := showFn(ctx, rootDir, branch+":"+rel)
		if showErr != nil {
			return fmt.Errorf("reading %s from %s: %w", rel, branch, showErr)
		}
		if err := atomicfile.MkdirWrite(dst, content, 0o755, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func resolveSafeApplyPath(rootDir, rel string) (string, error) {
	rootReal, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	rootReal = filepath.Clean(rootReal)
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("sift: invalid apply path %q", rel)
		}
	}
	cur := rootReal
	for i, part := range parts {
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				cur = filepath.Join(append([]string{cur}, parts[i:]...)...)
				break
			}
			return "", fmt.Errorf("stat %q: %w", rel, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("sift: apply path %q traverses symlink %q", rel, part)
		}
		cur = next
	}
	if !isWithinDir(rootReal, cur) {
		return "", fmt.Errorf("sift: apply path %q escapes workspace root", rel)
	}
	return cur, nil
}

func isWithinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
