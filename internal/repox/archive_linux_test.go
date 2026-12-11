package repox

import (
	"archive/zip"
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/git"
)

func TestPrepareArchiveAcrossFilesystems(t *testing.T) {
	repoPath := t.TempDir()
	appDataPath, err := os.MkdirTemp("/dev/shm", "gogs-archive-*")
	if err != nil {
		t.Skipf("Shared memory filesystem unavailable: %v", err)
	}
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(appDataPath)) })

	var repoStat, appDataStat syscall.Stat_t
	require.NoError(t, syscall.Stat(repoPath, &repoStat))
	require.NoError(t, syscall.Stat(appDataPath, &appDataStat))
	if repoStat.Dev == appDataStat.Dev {
		t.Skip("Repository and application data are on the same filesystem.")
	}
	conf.SetMockServer(t, conf.ServerOpts{AppDataPath: appDataPath})

	for _, args := range [][]string{
		{"init", "--initial-branch=main"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "initial commit"},
	} {
		output, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repoPath}, args...)...).CombinedOutput()
		require.NoError(t, err, "%s", output)
	}
	repo, err := git.Open(repoPath)
	require.NoError(t, err)

	archivePath, name, err := PrepareArchive(t.Context(), repo, "example", "main.zip")
	require.NoError(t, err)
	require.Equal(t, "example-main.zip", name)
	archive, err := zip.OpenReader(archivePath)
	require.NoError(t, err)
	require.NoError(t, archive.Close())
}
