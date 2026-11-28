package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/griffin/core/internal/system1"
)

// Worktree represents a temporary sandboxed Git worktree for task execution.
type Worktree struct {
	TaskID string // associated task ID
	Repo   string // absolute path of the owner's repo
	Base   string // base ref, default the repo's current branch HEAD
	Branch string // griffin/task-<id>
	Dir    string // ~/griffin-worktrees/<id>
}

// TestResult captures test execution output and status.
type TestResult struct {
	Command  string
	ExitCode int
	Output   string
	Duration time.Duration
}

// DiffResult captures the git diff between base and worktree HEAD.
type DiffResult struct {
	Patch        string
	FilesChanged int
	Insertions   int
	Deletions    int
	Summary      string
}

// Worktrees manages sandboxed git worktree operations and safety gating.
type Worktrees struct {
	Root   string                                                                                  // ~/griffin-worktrees
	Run    func(ctx context.Context, dir string, name string, args ...string) (string, int, error) // fakeable for tests
	Gate   *system1.Gate
	MaxAge time.Duration // default 7 days
}

var (
	ErrGateDenied = system1.ErrGateDenied
	ErrGateHold   = system1.ErrGateHold

	filesChangedRegex = regexp.MustCompile(`(\d+)\s+file[s]?\s+changed`)
	insertionsRegex   = regexp.MustCompile(`(\d+)\s+insertion[s]?\(\+\)`)
	deletionsRegex    = regexp.MustCompile(`(\d+)\s+deletion[s]?\(-\)`)
)

// NewWorktrees creates a Worktrees manager.
func NewWorktrees(root string, gate *system1.Gate) *Worktrees {
	if root == "" {
		home := os.Getenv("HOME")
		if home == "" {
			home = "/tmp"
		}
		root = filepath.Join(home, "griffin-worktrees")
	}
	return &Worktrees{
		Root:   root,
		Gate:   gate,
		MaxAge: 7 * 24 * time.Hour,
	}
}

func (w *Worktrees) runCmd(ctx context.Context, dir string, name string, args ...string) (string, int, error) {
	if w.Run != nil {
		return w.Run(ctx, dir, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	err := cmd.Run()
	out := outBuf.String()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return out, exitErr.ExitCode(), nil
		}
		return out, -1, err
	}
	return out, 0, nil
}

// Create refuses a repo with no .git, a dirty base is fine (worktree is separate); errors if Dir exists.
func (w *Worktrees) Create(ctx context.Context, taskID, repo, base string) (*Worktree, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, errors.New("taskID is required")
	}
	if strings.TrimSpace(repo) == "" {
		return nil, errors.New("repo path is required")
	}

	repoAbs, err := filepath.Abs(repo)
	if err != nil {
		return nil, fmt.Errorf("invalid repo path: %w", err)
	}

	// Verify that repo contains .git
	gitDir := filepath.Join(repoAbs, ".git")
	if _, err := os.Stat(gitDir); err != nil {
		return nil, fmt.Errorf("not a git repository (missing .git): %s", repoAbs)
	}

	root := w.Root
	if root == "" {
		home := os.Getenv("HOME")
		if home == "" {
			home = "/tmp"
		}
		root = filepath.Join(home, "griffin-worktrees")
	}

	dir := filepath.Join(root, taskID)
	if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("worktree directory already exists: %s", dir)
	}

	// Determine base ref if omitted
	if strings.TrimSpace(base) == "" {
		out, exit, _ := w.runCmd(ctx, repoAbs, "git", "rev-parse", "--abbrev-ref", "HEAD")
		base = strings.TrimSpace(out)
		if exit != 0 || base == "" || base == "HEAD" {
			out2, exit2, _ := w.runCmd(ctx, repoAbs, "git", "rev-parse", "HEAD")
			if exit2 == 0 {
				base = strings.TrimSpace(out2)
			}
		}
	}
	if strings.TrimSpace(base) == "" {
		base = "HEAD"
	}

	branch := "griffin/task-" + taskID
	_ = os.MkdirAll(root, 0755)

	out, exit, err := w.runCmd(ctx, repoAbs, "git", "worktree", "add", "-b", branch, dir, base)
	if err != nil || exit != 0 {
		return nil, fmt.Errorf("git worktree add failed (exit %d): %s: %w", exit, strings.TrimSpace(out), err)
	}

	return &Worktree{
		TaskID: taskID,
		Repo:   repoAbs,
		Base:   base,
		Branch: branch,
		Dir:    dir,
	}, nil
}

// Exec runs one command inside the worktree after the gate; Deny returns ErrGateDenied, Hold returns ErrGateHold.
func (w *Worktrees) Exec(ctx context.Context, wt *Worktree, command string, timeout time.Duration) (stdout, stderr string, exit int, err error) {
	if wt == nil || wt.Dir == "" {
		return "", "", -1, errors.New("invalid worktree")
	}

	if w.Gate != nil {
		res := w.Gate.Check(ctx, system1.GateInput{
			Kind:         "shell_run",
			Text:         command,
			Cwd:          wt.Dir,
			WorktreeRoot: wt.Dir,
		})
		if res.Verdict == system1.Deny {
			return "", "", -1, ErrGateDenied
		}
		if res.Verdict == system1.Hold {
			return "", "", -1, ErrGateHold
		}
	}

	execCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	if w.Run != nil {
		out, code, rerr := w.Run(execCtx, wt.Dir, "sh", "-c", command)
		return out, "", code, rerr
	}

	cmd := exec.CommandContext(execCtx, "sh", "-c", command)
	cmd.Dir = wt.Dir
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	rerr := cmd.Run()
	stdout = outBuf.String()
	stderr = errBuf.String()
	exit = 0
	if rerr != nil {
		var exitErr *exec.ExitError
		if errors.As(rerr, &exitErr) {
			exit = exitErr.ExitCode()
		} else {
			exit = -1
		}
	}
	return stdout, stderr, exit, rerr
}

// Test detects go/npm/pytest/cargo in the worktree and runs tests with a 10-minute cap.
// If none of these project types is detected, it returns (nil, nil).
func (w *Worktrees) Test(ctx context.Context, wt *Worktree) (*TestResult, error) {
	if wt == nil || wt.Dir == "" {
		return nil, errors.New("invalid worktree")
	}

	testCmd := ""
	if fileExists(filepath.Join(wt.Dir, "go.mod")) {
		testCmd = "go test ./..."
	} else if fileExists(filepath.Join(wt.Dir, "package.json")) {
		testCmd = "npm test"
	} else if fileExists(filepath.Join(wt.Dir, "Cargo.toml")) {
		testCmd = "cargo test"
	} else if fileExists(filepath.Join(wt.Dir, "pytest.ini")) ||
		fileExists(filepath.Join(wt.Dir, "pyproject.toml")) ||
		fileExists(filepath.Join(wt.Dir, "setup.py")) {
		testCmd = "pytest"
	}

	if testCmd == "" {
		return nil, nil
	}

	testCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	start := time.Now()
	stdout, stderr, exit, err := w.Exec(testCtx, wt, testCmd, 10*time.Minute)
	duration := time.Since(start)

	combined := stdout
	if stderr != "" {
		if combined != "" {
			combined += "\n"
		}
		combined += stderr
	}

	return &TestResult{
		Command:  testCmd,
		ExitCode: exit,
		Output:   combined,
		Duration: duration,
	}, err
}

// Diff runs `git add -A && git commit` (if uncommitted changes exist) and returns `git diff <base>...HEAD`.
func (w *Worktrees) Diff(ctx context.Context, wt *Worktree) (*DiffResult, error) {
	if wt == nil || wt.Dir == "" {
		return nil, errors.New("invalid worktree")
	}

	// 1. Commit uncommitted changes if any exist
	status, _, _ := w.runCmd(ctx, wt.Dir, "git", "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		_, _, _ = w.runCmd(ctx, wt.Dir, "git", "add", "-A")
		_, _, _ = w.runCmd(ctx, wt.Dir, "git", "commit", "-m", "griffin: changes for task "+wt.TaskID, "--allow-empty")
	}

	baseRef := wt.Base
	if baseRef == "" {
		baseRef = "HEAD~1"
	}

	// 2. Compute patch
	patch, exit, err := w.runCmd(ctx, wt.Dir, "git", "diff", baseRef+"...HEAD")
	if exit != 0 || err != nil {
		// Fallback to two-dot diff
		patch, _, _ = w.runCmd(ctx, wt.Dir, "git", "diff", baseRef, "HEAD")
	}

	// 3. Compute summary (--stat)
	summary, _, _ := w.runCmd(ctx, wt.Dir, "git", "diff", "--stat", baseRef+"...HEAD")
	if summary == "" {
		summary, _, _ = w.runCmd(ctx, wt.Dir, "git", "diff", "--stat", baseRef, "HEAD")
	}

	// 4. Compute shortstat
	shortstat, _, _ := w.runCmd(ctx, wt.Dir, "git", "diff", "--shortstat", baseRef+"...HEAD")
	if shortstat == "" {
		shortstat, _, _ = w.runCmd(ctx, wt.Dir, "git", "diff", "--shortstat", baseRef, "HEAD")
	}

	var filesChanged, insertions, deletions int
	if m := filesChangedRegex.FindStringSubmatch(shortstat); len(m) > 1 {
		filesChanged, _ = strconv.Atoi(m[1])
	}
	if m := insertionsRegex.FindStringSubmatch(shortstat); len(m) > 1 {
		insertions, _ = strconv.Atoi(m[1])
	}
	if m := deletionsRegex.FindStringSubmatch(shortstat); len(m) > 1 {
		deletions, _ = strconv.Atoi(m[1])
	}

	return &DiffResult{
		Patch:        patch,
		FilesChanged: filesChanged,
		Insertions:   insertions,
		Deletions:    deletions,
		Summary:      strings.TrimSpace(summary),
	}, nil
}

// Remove cleans up the worktree directory and deletes the task branch (only griffin/task-* branches).
func (w *Worktrees) Remove(ctx context.Context, wt *Worktree) error {
	if wt == nil {
		return errors.New("invalid worktree")
	}

	// 1. Remove git worktree
	if wt.Repo != "" && wt.Dir != "" {
		_, _, _ = w.runCmd(ctx, wt.Repo, "git", "worktree", "remove", "--force", wt.Dir)
	}

	// 2. Delete branch only if prefixed with griffin/task-
	if strings.HasPrefix(wt.Branch, "griffin/task-") && wt.Repo != "" {
		_, _, _ = w.runCmd(ctx, wt.Repo, "git", "branch", "-D", wt.Branch)
	}

	// 3. Remove worktree directory from filesystem if still present
	if wt.Dir != "" {
		_ = os.RemoveAll(wt.Dir)
	}

	return nil
}

// Prune sweeps worktree directories older than MaxAge (default 7 days).
func (w *Worktrees) Prune(ctx context.Context, now time.Time) (removed int, err error) {
	root := w.Root
	if root == "" {
		home := os.Getenv("HOME")
		if home == "" {
			home = "/tmp"
		}
		root = filepath.Join(home, "griffin-worktrees")
	}

	maxAge := w.MaxAge
	if maxAge <= 0 {
		maxAge = 7 * 24 * time.Hour
	}

	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read worktrees root: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			path := filepath.Join(root, entry.Name())
			if err := os.RemoveAll(path); err == nil {
				removed++
			}
		}
	}

	return removed, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
