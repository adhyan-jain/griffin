package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/system1"
)

func setupTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}

	run("init")
	run("config", "user.name", "Griffin Test")
	run("config", "user.email", "test@example.com")
	run("config", "commit.gpgsign", "false")

	readme := filepath.Join(dir, "README.md")
	require.NoError(t, os.WriteFile(readme, []byte("# Initial Project\n"), 0644))

	run("add", "README.md")
	run("commit", "-m", "initial commit")

	return dir
}

func TestWorktrees_RefusedNonRepo(t *testing.T) {
	nonRepo := t.TempDir()
	wts := NewWorktrees(t.TempDir(), nil)

	_, err := wts.Create(context.Background(), "task-non-repo", nonRepo, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing .git")
}

func TestWorktrees_CreateExecTestDiffRemove(t *testing.T) {
	repoDir := setupTestGitRepo(t)
	worktreesRoot := t.TempDir()
	gate := system1.NewGate()
	wts := NewWorktrees(worktreesRoot, gate)

	ctx := context.Background()
	taskID := "task-42"

	// 1. Create worktree
	wt, err := wts.Create(ctx, taskID, repoDir, "")
	require.NoError(t, err)
	require.NotNil(t, wt)
	assert.Equal(t, taskID, wt.TaskID)
	assert.Equal(t, "griffin/task-"+taskID, wt.Branch)
	assert.DirExists(t, wt.Dir)

	// Refuse duplicate create
	_, dupErr := wts.Create(ctx, taskID, repoDir, "")
	require.Error(t, dupErr)
	assert.Contains(t, dupErr.Error(), "already exists")

	// 2. Exec allowed command
	stdout, stderr, exit, err := wts.Exec(ctx, wt, "echo hello-worktree", 5*time.Second)
	require.NoError(t, err)
	assert.Equal(t, 0, exit)
	assert.Contains(t, stdout, "hello-worktree")
	assert.Empty(t, stderr)

	// Exec safety gate denial
	_, _, _, gateErr := wts.Exec(ctx, wt, "rm -rf ~", 5*time.Second)
	require.ErrorIs(t, gateErr, ErrGateDenied)

	_, _, _, gateHoldErr := wts.Exec(ctx, wt, "cat ~/.aws/credentials", 5*time.Second)
	require.ErrorIs(t, gateHoldErr, ErrGateDenied)

	// 3. Test detection: no test framework initially -> returns (nil, nil)
	testRes, err := wts.Test(ctx, wt)
	require.NoError(t, err)
	assert.Nil(t, testRes)

	// Add Go module and passing unit test
	goMod := filepath.Join(wt.Dir, "go.mod")
	require.NoError(t, os.WriteFile(goMod, []byte("module worktreetest\n\ngo 1.22\n"), 0644))
	testFile := filepath.Join(wt.Dir, "worktree_test.go")
	require.NoError(t, os.WriteFile(testFile, []byte("package main\nimport \"testing\"\nfunc TestSample(t *testing.T) {}\n"), 0644))

	testRes, err = wts.Test(ctx, wt)
	require.NoError(t, err)
	require.NotNil(t, testRes)
	assert.Equal(t, "go test ./...", testRes.Command)
	assert.Equal(t, 0, testRes.ExitCode)
	assert.True(t, testRes.Duration > 0)

	// 4. Diff: modify README.md
	readmePath := filepath.Join(wt.Dir, "README.md")
	require.NoError(t, os.WriteFile(readmePath, []byte("# Updated Project in Worktree\nAdded line 2\n"), 0644))

	diffRes, err := wts.Diff(ctx, wt)
	require.NoError(t, err)
	require.NotNil(t, diffRes)
	assert.GreaterOrEqual(t, diffRes.FilesChanged, 1)
	assert.GreaterOrEqual(t, diffRes.Insertions, 1)
	assert.Contains(t, diffRes.Patch, "Updated Project in Worktree")
	assert.NotEmpty(t, diffRes.Summary)

	// The owner's main repo must still be completely untouched
	ownerReadme, err := os.ReadFile(filepath.Join(repoDir, "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "# Initial Project\n", string(ownerReadme), "original repo must stay clean")

	// 5. Remove worktree
	err = wts.Remove(ctx, wt)
	require.NoError(t, err)
	assert.NoDirExists(t, wt.Dir, "worktree dir must be removed")

	// Verify branch was deleted
	checkCmd := exec.Command("git", "branch", "--list", wt.Branch)
	checkCmd.Dir = repoDir
	out, err := checkCmd.Output()
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(string(out)), "task branch must be deleted")
}

func TestWorktrees_Prune(t *testing.T) {
	root := t.TempDir()
	wts := NewWorktrees(root, nil)
	wts.MaxAge = 24 * time.Hour

	// Recent worktree
	recentDir := filepath.Join(root, "recent-task")
	require.NoError(t, os.Mkdir(recentDir, 0755))

	// Old worktree (10 days ago)
	oldDir := filepath.Join(root, "old-task")
	require.NoError(t, os.Mkdir(oldDir, 0755))
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(oldDir, oldTime, oldTime))

	removed, err := wts.Prune(context.Background(), time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	assert.DirExists(t, recentDir)
	assert.NoDirExists(t, oldDir)
}
