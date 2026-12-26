package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/core"
	"xorm.io/xorm"

	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/markup"
	"gogs.io/gogs/internal/osutil"
)

func TestRepository_ComposeMetas(t *testing.T) {
	repo := &Repository{
		Name: "testrepo",
		Owner: &User{
			Name: "testuser",
		},
		ExternalTrackerFormat: "https://someurl.com/{user}/{repo}/{issue}",
	}

	t.Run("no external tracker is configured", func(t *testing.T) {
		repo.EnableExternalTracker = false

		metas := repo.ComposeMetas()
		assert.Equal(t, metas["repoLink"], repo.Link())

		// Should not have format and style if no external tracker is configured
		_, ok := metas["format"]
		assert.False(t, ok)
		_, ok = metas["style"]
		assert.False(t, ok)
	})

	t.Run("an external issue tracker is configured", func(t *testing.T) {
		repo.ExternalMetas = nil
		repo.EnableExternalTracker = true

		// Default to numeric issue style
		assert.Equal(t, markup.IssueNameStyleNumeric, repo.ComposeMetas()["style"])
		repo.ExternalMetas = nil

		repo.ExternalTrackerStyle = markup.IssueNameStyleNumeric
		assert.Equal(t, markup.IssueNameStyleNumeric, repo.ComposeMetas()["style"])
		repo.ExternalMetas = nil

		repo.ExternalTrackerStyle = markup.IssueNameStyleAlphanumeric
		assert.Equal(t, markup.IssueNameStyleAlphanumeric, repo.ComposeMetas()["style"])
		repo.ExternalMetas = nil

		metas := repo.ComposeMetas()
		assert.Equal(t, "testuser", metas["user"])
		assert.Equal(t, "testrepo", metas["repo"])
		assert.Equal(t, "https://someurl.com/{user}/{repo}/{issue}", metas["format"])
	})
}

func Test_CreateRepository_PreventDeletion(t *testing.T) {
	tempRepositoryRoot := filepath.Join(os.TempDir(), "createRepository-tempRepositoryRoot")
	conf.SetMockRepository(
		t,
		conf.RepositoryOpts{
			Root: tempRepositoryRoot,
		},
	)
	err := os.RemoveAll(tempRepositoryRoot)
	require.NoError(t, err)
	defer func() { _ = os.RemoveAll(tempRepositoryRoot) }()

	owner := &User{Name: "testuser"}
	opts := CreateRepoOptionsLegacy{Name: "safety-test"}
	repoPath := RepoPath(owner.Name, opts.Name)
	require.NoError(t, os.MkdirAll(repoPath, os.ModePerm))

	canary := filepath.Join(repoPath, "canary.txt")
	require.NoError(t, os.WriteFile(canary, []byte("should survive"), 0o644))

	_, err = CreateRepository(owner, owner, opts)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "repository directory already exists")
	assert.True(t, osutil.Exist(canary))
}

func TestGetRepoInitFile(t *testing.T) {
	before := Readmes
	t.Cleanup(func() { Readmes = before })
	Readmes = []string{"Default"}

	data, err := getRepoInitFile("readme", "Default")
	require.NoError(t, err)
	assert.NotEmpty(t, data)

	for _, name := range []string{
		"",
		"../../app.ini",
		`..\app.ini`,
		`Default\..\..\app.ini`,
		"Default/../../app.ini",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := getRepoInitFile("readme", name)
			assert.Error(t, err)
		})
	}

	// Only names of known templates are accepted, even when the file exists.
	Readmes = nil
	_, err = getRepoInitFile("readme", "Default")
	assert.Error(t, err)
}

func setTestEngine(t *testing.T) {
	t.Helper()

	engine, err := xorm.NewEngine("sqlite3", "file:"+filepath.ToSlash(filepath.Join(t.TempDir(), "gogs.db")))
	require.NoError(t, err)
	engine.SetMapper(core.GonicMapper{})
	require.NoError(t, engine.Sync2(new(User), new(Repository), new(Access)))

	before := x
	x = engine
	t.Cleanup(func() {
		x = before
		_ = engine.Close()
	})
}

func TestRepositoryQueries_Context(t *testing.T) {
	setTestEngine(t)

	owner := &User{Name: "alice", LowerName: "alice", Email: "alice@example.com"}
	_, err := x.Insert(owner)
	require.NoError(t, err)
	base := &Repository{OwnerID: owner.ID, Name: "base", LowerName: "base"}
	_, err = x.Insert(base)
	require.NoError(t, err)
	fork := &Repository{OwnerID: owner.ID, Name: "fork", LowerName: "fork", IsFork: true, ForkID: base.ID}
	_, err = x.Insert(fork)
	require.NoError(t, err)

	opts := func() *SearchRepoOptions {
		return &SearchRepoOptions{OrderBy: "id ASC", PageSize: 10}
	}

	t.Run("results are complete", func(t *testing.T) {
		repos, count, err := SearchRepositoryByName(t.Context(), opts())
		require.NoError(t, err)
		assert.Equal(t, int64(2), count)
		require.Len(t, repos, 2)

		require.NoError(t, RepositoryList(repos).LoadAttributes(t.Context()))
		assert.Equal(t, "alice", repos[0].Owner.Name)
		require.NotNil(t, repos[1].BaseRepo)
		assert.Equal(t, "base", repos[1].BaseRepo.Name)
	})

	// Under heavy load, requests queue for a connection. The ones whose client is
	// gone must leave the queue instead of running their queries later.
	t.Run("stops waiting for a connection", func(t *testing.T) {
		x.SetMaxOpenConns(1)
		conn, err := x.DB().Conn(t.Context())
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()

		for name, query := range map[string]func(ctx context.Context) error{
			"search": func(ctx context.Context) error {
				_, _, err := SearchRepositoryByName(ctx, opts())
				return err
			},
			"load attributes": func(ctx context.Context) error {
				return RepositoryList{fork}.LoadAttributes(ctx)
			},
		} {
			t.Run(name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
				defer cancel()

				done := make(chan error, 1)
				go func() { done <- query(ctx) }()
				select {
				case err := <-done:
					assert.ErrorContains(t, err, context.DeadlineExceeded.Error())
				case <-time.After(5 * time.Second):
					t.Fatal("Still waiting for a connection after the context ended")
				}
			})
		}
	})
}
