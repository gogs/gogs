package web

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/database"
	"gogs.io/gogs/internal/git"
	"gogs.io/gogs/internal/repox"
)

func TestTagNavigationWithBranchCollisions(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	filename := "version.txt"
	for _, text := range []string{"tag contents", "branch contents"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, filename), []byte(text), 0o600))
		run("add", filename)
		run("commit", "-q", "-m", text)
	}
	run("tag", "-a", "release", "-m", "tagged", "HEAD^")
	run("tag", "train/v2", "HEAD^")
	run("branch", "release", "HEAD")
	run("branch", "train", "HEAD")
	ctx := context.Background()
	repo, err := git.Open(dir)
	require.NoError(t, err)
	for _, tc := range []struct{ path, kind, ref, body string }{
		{"release/version.txt", "branch", "release", "branch contents"},
		{"~tag/release/version.txt", "tag", "~tag/release", "tag contents"},
		{"~tag/train/v2/version.txt", "tag", "~tag/train/v2", "tag contents"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			selected, err := resolveRepoRef(ctx, &database.Repository{DefaultBranch: "main"}, repo, tc.path)
			require.NoError(t, err)
			require.NotNil(t, selected)
			assert.Equal(t, tc.ref, selected.Name)
			assert.Equal(t, tc.kind, selected.Type)
			assert.Equal(t, filename, selected.Path)
			entry, err := selected.Commit.TreeEntry(ctx, selected.Path)
			require.NoError(t, err)
			contents, err := entry.Blob().Bytes(ctx)
			require.NoError(t, err)
			assert.Equal(t, tc.body, string(contents))
		})
	}
	unknown, err := resolveRepoRef(ctx, &database.Repository{}, repo, "~tag/missing")
	require.NoError(t, err)
	assert.Nil(t, unknown)

	raw, name, err := resolveRawFileRef(ctx, repo, "~tag", "train/v2/version.txt")
	require.NoError(t, err)
	assert.Equal(t, run("rev-parse", "HEAD^"), raw.ID.String())
	assert.Equal(t, filename, name)

	old := conf.Server.AppDataPath
	conf.Server.AppDataPath = t.TempDir()
	t.Cleanup(func() { conf.Server.AppDataPath = old })
	archive, download, err := repox.PrepareArchive(ctx, repo, "sample", "~tag/release.zip")
	require.NoError(t, err)
	assert.Equal(t, "sample-release.zip", download)
	reader, err := zip.OpenReader(archive)
	require.NoError(t, err)
	defer reader.Close()
	file, err := reader.Open(filepath.Base(dir) + "/" + filename)
	require.NoError(t, err)
	defer file.Close()
	contents, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, "tag contents", string(contents))
}
