// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package secretscan

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

func listObjects(ctx context.Context, dir, ref string) (order []string, paths map[string]string, err error) {
	list, err := gitIn(ctx, dir, "rev-list", "--objects", "--filter=blob:limit=1m", "--filter-provided-objects", ref)
	if err != nil {
		// An older Git without --filter-provided-objects.
		if list, err = gitIn(ctx, dir, "rev-list", "--objects", ref); err != nil {
			return nil, nil, err
		}
	}
	// Each object once, with the path it's read as.
	paths = map[string]string{}
	for _, line := range strings.Split(list, "\n") {
		sha, path, ok := strings.Cut(line, " ")
		if !ok || path == "" {
			continue // a commit, or the root tree
		}
		first, seen := paths[sha]
		if !seen {
			order = append(order, sha)
		}
		if !seen || !configFile(first) && configFile(path) {
			paths[sha] = path
		}
	}
	return order, paths, nil
}

func readBatchObjects(r *bufio.Reader, paths map[string]string, maxFiles int) (found []Finding, complete bool, err error) {
	complete = true
	files := 0
	for {
		head, err := r.ReadString('\n')
		if err == io.EOF {
			return found, complete, nil
		}
		if err != nil {
			return nil, false, err
		}
		f := strings.Fields(head) // <sha> <type> <size>, or <sha> missing
		if len(f) < 3 {
			continue
		}
		if f[1] == "blob" && files == maxFiles {
			// One more file than it reads: the rest isn't read at all.
			return found, false, nil
		}
		size, _ := strconv.Atoi(f[2])
		body := make([]byte, size+1) // its content and a newline
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, false, err
		}
		if f[1] == "blob" {
			files++
			found = append(found, Scan(paths[f[0]], bytes.TrimSuffix(body, []byte("\n")))...)
		}
	}
}

// History finds the secrets in every file of the history ref has in the
// repository at dir (each version of each file once, those under 1 MB),
// for a repository about to be shared: its past commits go with it. At
// most maxFiles files are read (folders don't count); complete says
// whether that was all of them. A version seen at several paths is read
// as a settings file when one of them is one (.env, a .json…), where a
// long random value assigned to a key-like name is a secret.
func History(ctx context.Context, dir, ref string, maxFiles int) (found []Finding, complete bool, err error) {
	order, paths, err := listObjects(ctx, dir, ref)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "cat-file", "--batch")
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, false, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	go func() {
		defer in.Close()
		for _, sha := range order {
			if _, err := fmt.Fprintln(in, sha); err != nil {
				return
			}
		}
	}()
	found, complete, readErr := readBatchObjects(bufio.NewReader(out), paths, maxFiles)
	if readErr != nil {
		_ = cmd.Wait()
		return nil, false, readErr
	}
	if !complete {
		cancel()
		_ = cmd.Wait()
		return found, false, nil
	}
	if err := cmd.Wait(); err != nil {
		return nil, false, err
	}
	return found, true, nil
}
