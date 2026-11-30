package integrationtests

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gogs.io/gogs/internal/database"
	"gogs.io/gogs/internal/git"
	"gogs.io/gogs/internal/repox"
)

// apiV1ForkRepository forks the repository to a new user, and returns the fork
// and the user.
func apiV1ForkRepository(t *testing.T, base *Repository) (*Repository, *User) {
	t.Helper()

	forker := seedUser(t, CreateUserOptions{})
	ctx := context.WithoutCancel(t.Context())
	forkOwner, err := database.Handle.Users().GetByID(ctx, forker.ID)
	require.NoError(t, err)
	baseRepo, err := getRepository(t, base.ID)
	require.NoError(t, err)
	forkName := UniqueName("fork-")
	fork, err := database.Handle.Repositories().Fork(ctx, logger, forkOwner, forkOwner, baseRepo, forkName, "")
	require.NoError(t, err)
	return &Repository{ID: fork.ID, Owner: forker.Name, Name: forkName}, forker
}

func TestAPIV1EditRepository(t *testing.T) {
	t.Parallel()

	owner := seedUser(t, CreateUserOptions{})
	repo := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true})
	api := apiV1Client(t, owner)

	t.Run("permissions", func(t *testing.T) {
		edit := map[string]any{"description": "Edited"}
		status, body := newClient(t).do(http.MethodPatch, apiV1RepoPath(repo, ""), edit)
		assert.Equal(t, http.StatusUnauthorized, status, "unauthenticated, response: %s", body)

		other := apiV1Client(t, seedUser(t, CreateUserOptions{}))
		status, body = other.do(http.MethodPatch, apiV1RepoPath(repo, ""), edit)
		assert.Equal(t, http.StatusForbidden, status, "another user, response: %s", body)

		private := seedRepository(t, owner.ID, CreateRepositoryOptions{Private: true})
		status, body = other.do(http.MethodPatch, apiV1RepoPath(private, ""), edit)
		assert.Equal(t, http.StatusNotFound, status, "another user of a private repository, response: %s", body)

		writer := seedUser(t, CreateUserOptions{})
		status, body = api.do(http.MethodPut, apiV1RepoPath(repo, "/collaborators/"+writer.Name), map[string]any{"permission": "write"})
		require.Equal(t, http.StatusNoContent, status, "response: %s", body)
		status, body = apiV1Client(t, writer).do(http.MethodPatch, apiV1RepoPath(repo, ""), edit)
		assert.Equal(t, http.StatusForbidden, status, "collaborator with write access, response: %s", body)

		got, err := getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.Empty(t, got.Description, "description changed without permission")

		admin := seedUser(t, CreateUserOptions{})
		status, body = api.do(http.MethodPut, apiV1RepoPath(repo, "/collaborators/"+admin.Name), map[string]any{"permission": "admin"})
		require.Equal(t, http.StatusNoContent, status, "response: %s", body)
		var edited apiV1Repo
		apiV1Client(t, admin).doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), edit, http.StatusOK, &edited)
		assert.Equal(t, "Edited", edited.Description)
		require.NotNil(t, edited.Permissions)
		assert.True(t, edited.Permissions.Admin)

		siteAdmin := apiV1Client(t, seedUser(t, CreateUserOptions{Admin: true}))
		siteAdmin.doJSON(http.MethodPatch, apiV1RepoPath(private, ""), edit, http.StatusOK, &edited)
		assert.Equal(t, "Edited", edited.Description, "edited by a site admin")

		// The description is left for the next subtests to start from.
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"description": ""}, http.StatusOK, &edited)
	})

	t.Run("settings", func(t *testing.T) {
		var edited apiV1Repo
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{
			"description": "A repository",
			"website":     "https://example.com",
			"private":     true,
		}, http.StatusOK, &edited)
		assert.Equal(t, repo.Name, edited.Name)
		assert.Equal(t, "A repository", edited.Description)
		assert.True(t, edited.Private)
		assert.Equal(t, "main", edited.DefaultBranch)
		require.NotNil(t, edited.Permissions)
		assert.True(t, edited.Permissions.Admin)

		got, err := getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.Equal(t, "A repository", got.Description)
		assert.Equal(t, "https://example.com", got.Website)
		assert.True(t, got.IsPrivate)
		assert.NoFileExists(t, repox.RepositoryPath(repo.Owner, repo.Name)+"/git-daemon-export-ok", "private repository is exported to the Git daemon")

		// What is left out stays as it is.
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"description": "Changed"}, http.StatusOK, &edited)
		assert.Equal(t, "Changed", edited.Description)
		assert.True(t, edited.Private)
		got, err = getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.Equal(t, "https://example.com", got.Website)

		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{}, http.StatusOK, &edited)
		assert.Equal(t, "Changed", edited.Description, "an empty request changed the description")
		assert.True(t, edited.Private, "an empty request changed the visibility")

		// Empty values clear the text, and the repository can be public again.
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{
			"description": "",
			"website":     "",
			"private":     false,
		}, http.StatusOK, &edited)
		assert.Empty(t, edited.Description)
		assert.False(t, edited.Private)
		got, err = getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.Empty(t, got.Website)
		assert.False(t, got.IsPrivate)
		assert.FileExists(t, repox.RepositoryPath(repo.Owner, repo.Name)+"/git-daemon-export-ok", "public repository is not exported to the Git daemon")
	})

	t.Run("validation", func(t *testing.T) {
		taken := seedRepository(t, owner.ID, CreateRepositoryOptions{})
		tests := []struct {
			name string
			body map[string]any
		}{
			{name: "empty name", body: map[string]any{"name": ""}},
			{name: "name with a space", body: map[string]any{"name": "a b"}},
			{name: "name with a slash", body: map[string]any{"name": "a/b"}},
			{name: "long name", body: map[string]any{"name": strings.Repeat("a", 101)}},
			{name: "reserved name", body: map[string]any{"name": ".."}},
			{name: "reserved suffix", body: map[string]any{"name": "repo.git"}},
			{name: "taken name", body: map[string]any{"name": taken.Name}},
			{name: "taken name in other case", body: map[string]any{"name": strings.ToUpper(taken.Name)}},
			{name: "long description", body: map[string]any{"description": strings.Repeat("a", 513)}},
			{name: "long website", body: map[string]any{"website": "https://example.com/" + strings.Repeat("a", 100)}},
			{name: "website without a scheme", body: map[string]any{"website": "example.com"}},
			{name: "website that runs script", body: map[string]any{"website": "javascript:alert(1)"}},
			{name: "empty default branch", body: map[string]any{"default_branch": ""}},
			{name: "unknown default branch", body: map[string]any{"default_branch": "unknown"}},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				// Another valid change in the same request must not be applied.
				if _, ok := test.body["website"]; !ok {
					test.body["website"] = "https://rejected.example.com"
				}
				status, body := api.do(http.MethodPatch, apiV1RepoPath(repo, ""), test.body)
				assert.Equal(t, http.StatusUnprocessableEntity, status, "response: %s", body)
			})
		}

		got, err := getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.NotEqual(t, "https://rejected.example.com", got.Website, "a rejected request changed the website")
		assert.Equal(t, repo.Name, got.Name)
		assert.DirExists(t, repox.RepositoryPath(repo.Owner, repo.Name))

		status, body := api.do(http.MethodPatch, apiV1RepoPath(&Repository{Owner: owner.Name, Name: UniqueName("missing-")}, ""), map[string]any{})
		assert.Equal(t, http.StatusNotFound, status, "response: %s", body)

		status, _, body = api.doRaw(http.MethodPatch, apiV1RepoPath(repo, ""), "application/json", strings.NewReader("{"))
		assert.Equal(t, http.StatusBadRequest, status, "malformed body, response: %s", body)
	})

	t.Run("rename", func(t *testing.T) {
		repo := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true})
		oldPath := repox.RepositoryPath(repo.Owner, repo.Name)
		require.DirExists(t, oldPath)

		newName := UniqueName("renamed-")
		var edited apiV1Repo
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"name": newName}, http.StatusOK, &edited)
		assert.Equal(t, newName, edited.Name)
		assert.Equal(t, owner.Name+"/"+newName, edited.FullName)

		renamed := &Repository{ID: repo.ID, Owner: owner.Name, Name: newName}
		assert.NoDirExists(t, oldPath)
		assert.DirExists(t, repox.RepositoryPath(renamed.Owner, renamed.Name))
		var got apiV1Repo
		api.doJSON(http.MethodGet, apiV1RepoPath(renamed, ""), nil, http.StatusOK, &got)
		assert.Equal(t, repo.ID, got.ID)
		status, body := api.do(http.MethodGet, apiV1RepoPath(repo, ""), nil)
		assert.Equal(t, http.StatusNotFound, status, "old name, response: %s", body)

		var readme apiV1Content
		api.doJSON(http.MethodGet, apiV1RepoPath(renamed, "/contents/README.md"), nil, http.StatusOK, &readme)
		assert.Equal(t, "file", readme.Type)

		// The name can change in case only, and stays the same when it is sent
		// again.
		upper := strings.ToUpper(newName)
		api.doJSON(http.MethodPatch, apiV1RepoPath(renamed, ""), map[string]any{"name": upper}, http.StatusOK, &edited)
		assert.Equal(t, upper, edited.Name)
		saved, err := getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.Equal(t, upper, saved.Name)
		assert.DirExists(t, repox.RepositoryPath(renamed.Owner, newName))
		api.doJSON(http.MethodPatch, apiV1RepoPath(renamed, ""), map[string]any{"name": upper}, http.StatusOK, &edited)
		assert.Equal(t, upper, edited.Name)

		// Renaming and changing other settings goes together.
		again := UniqueName("again-")
		api.doJSON(http.MethodPatch, apiV1RepoPath(renamed, ""), map[string]any{"name": again, "description": "Both"}, http.StatusOK, &edited)
		assert.Equal(t, again, edited.Name)
		assert.Equal(t, "Both", edited.Description)
	})

	t.Run("default branch", func(t *testing.T) {
		repo := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true})
		repoPath := repox.RepositoryPath(repo.Owner, repo.Name)
		status, body := api.do(http.MethodPost, apiV1RepoPath(repo, "/branches"), map[string]any{"name": "develop"})
		require.Equal(t, http.StatusCreated, status, "response: %s", body)

		var edited apiV1Repo
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"default_branch": "develop"}, http.StatusOK, &edited)
		assert.Equal(t, "develop", edited.DefaultBranch)

		saved, err := getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.Equal(t, "develop", saved.DefaultBranch)
		head, err := git.RepoSymbolicRef(t.Context(), repoPath)
		require.NoError(t, err)
		assert.Equal(t, git.RefsHeads+"develop", head)

		// Sending the current default branch again changes nothing.
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"default_branch": "develop"}, http.StatusOK, &edited)
		assert.Equal(t, "develop", edited.DefaultBranch)

		// A rejected rename leaves the default branch alone.
		taken := seedRepository(t, owner.ID, CreateRepositoryOptions{})
		status, body = api.do(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"name": taken.Name, "default_branch": "main"})
		assert.Equal(t, http.StatusUnprocessableEntity, status, "response: %s", body)
		head, err = git.RepoSymbolicRef(t.Context(), repoPath)
		require.NoError(t, err)
		assert.Equal(t, git.RefsHeads+"develop", head)
		saved, err = getRepository(t, repo.ID)
		require.NoError(t, err)
		assert.Equal(t, "develop", saved.DefaultBranch)

		// Renaming and changing the default branch goes together.
		newName := UniqueName("renamed-")
		api.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"name": newName, "default_branch": "main"}, http.StatusOK, &edited)
		assert.Equal(t, newName, edited.Name)
		assert.Equal(t, "main", edited.DefaultBranch)
		head, err = git.RepoSymbolicRef(t.Context(), repox.RepositoryPath(owner.Name, newName))
		require.NoError(t, err)
		assert.Equal(t, git.RefsHeads+"main", head)

		empty := seedRepository(t, owner.ID, CreateRepositoryOptions{})
		status, body = api.do(http.MethodPatch, apiV1RepoPath(empty, ""), map[string]any{"default_branch": "develop"})
		assert.Equal(t, http.StatusUnprocessableEntity, status, "empty repository, response: %s", body)

		// A mirror follows the default branch of its source, but its other settings
		// can still change.
		mirror := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true})
		status, body = api.do(http.MethodPost, apiV1RepoPath(mirror, "/branches"), map[string]any{"name": "develop"})
		require.Equal(t, http.StatusCreated, status, "response: %s", body)
		mirrorRepo, err := getRepository(t, mirror.ID)
		require.NoError(t, err)
		mirrorRepo.IsMirror = true
		require.NoError(t, database.Handle.Repositories().Update(context.WithoutCancel(t.Context()), logger, mirrorRepo, false))
		status, body = api.do(http.MethodPatch, apiV1RepoPath(mirror, ""), map[string]any{"default_branch": "develop"})
		assert.Equal(t, http.StatusUnprocessableEntity, status, "mirror, response: %s", body)
		api.doJSON(http.MethodPatch, apiV1RepoPath(mirror, ""), map[string]any{"description": "A mirror", "default_branch": mirrorRepo.DefaultBranch}, http.StatusOK, &edited)
		assert.Equal(t, "A mirror", edited.Description)
	})

	t.Run("organization", func(t *testing.T) {
		org := orgSeed(t, owner.ID)
		orgRepo := seedRepository(t, org.ID, CreateRepositoryOptions{})

		var edited apiV1Repo
		api.doJSON(http.MethodPatch, apiV1RepoPath(orgRepo, ""), map[string]any{"description": "Of an organization", "private": true}, http.StatusOK, &edited)
		assert.Equal(t, "Of an organization", edited.Description)
		assert.True(t, edited.Private)
		assert.Equal(t, org.Name, edited.Owner.UserName)

		// A member of the organization who is on no team has no access to its
		// private repositories.
		member := seedUser(t, CreateUserOptions{})
		orgAddMember(t, org, member.ID)
		status, body := apiV1Client(t, member).do(http.MethodPatch, apiV1RepoPath(orgRepo, ""), map[string]any{"description": "Edited"})
		assert.Equal(t, http.StatusNotFound, status, "response: %s", body)
	})
}

func TestAPIV1EditRepositoryFork(t *testing.T) {
	t.Parallel()

	owner := seedUser(t, CreateUserOptions{})
	base := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true})
	fork, forker := apiV1ForkRepository(t, base)
	forkClient := apiV1Client(t, forker)

	// A fork has the visibility of its base repository.
	status, body := forkClient.do(http.MethodPatch, apiV1RepoPath(fork, ""), map[string]any{"private": true})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "response: %s", body)
	var edited apiV1Repo
	forkClient.doJSON(http.MethodPatch, apiV1RepoPath(fork, ""), map[string]any{"private": false, "description": "A fork"}, http.StatusOK, &edited)
	assert.False(t, edited.Private)
	assert.Equal(t, "A fork", edited.Description)
	assert.True(t, edited.Fork)
	require.NotNil(t, edited.Parent)
	assert.Equal(t, base.Name, edited.Parent.Name)

	// Making the base repository private makes the fork private.
	apiV1Client(t, owner).doJSON(http.MethodPatch, apiV1RepoPath(base, ""), map[string]any{"private": true}, http.StatusOK, &edited)
	assert.True(t, edited.Private)
	saved, err := getRepository(t, fork.ID)
	require.NoError(t, err)
	assert.True(t, saved.IsPrivate, "fork of a private repository is public")

	status, body = forkClient.do(http.MethodPatch, apiV1RepoPath(fork, ""), map[string]any{"private": false})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "response: %s", body)
	forkClient.doJSON(http.MethodPatch, apiV1RepoPath(fork, ""), map[string]any{"private": true}, http.StatusOK, &edited)
	assert.True(t, edited.Private)

	// The owner of the fork can no longer read the base repository, so the fork
	// shows no parent. Renaming it keeps it a fork of the same repository.
	renamed := UniqueName("renamed-fork-")
	forkClient.doJSON(http.MethodPatch, apiV1RepoPath(fork, ""), map[string]any{"name": renamed}, http.StatusOK, &edited)
	assert.Equal(t, renamed, edited.Name)
	assert.True(t, edited.Fork)
	assert.Nil(t, edited.Parent, "fork shows a base repository its owner cannot read")
	saved, err = getRepository(t, fork.ID)
	require.NoError(t, err)
	assert.Equal(t, base.ID, saved.ForkID)
}

func TestAPIV1EditRepositoryForcePrivate(t *testing.T) {
	t.Parallel()

	admin := seedUser(t, CreateUserOptions{Admin: true})
	owner := seedUser(t, CreateUserOptions{})
	forcePrivateClient := func(u *User) *client {
		c := apiV1Client(t, u)
		c.baseURL = forcePrivateServerURL
		return c
	}
	ownerClient := forcePrivateClient(owner)
	adminClient := forcePrivateClient(admin)

	repo := seedRepository(t, owner.ID, CreateRepositoryOptions{Private: true})
	status, body := ownerClient.do(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"private": false})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "response: %s", body)
	got, err := getRepository(t, repo.ID)
	require.NoError(t, err)
	assert.True(t, got.IsPrivate, "owner made the repository public")

	// Keeping the repository private is no change.
	var edited apiV1Repo
	ownerClient.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"private": true, "description": "Private"}, http.StatusOK, &edited)
	assert.True(t, edited.Private)

	adminClient.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"private": false}, http.StatusOK, &edited)
	assert.False(t, edited.Private)
	got, err = getRepository(t, repo.ID)
	require.NoError(t, err)
	assert.False(t, got.IsPrivate)

	// A public repository stays public when its owner sends the same visibility,
	// and its owner can make it private again.
	ownerClient.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"private": false}, http.StatusOK, &edited)
	assert.False(t, edited.Private)
	ownerClient.doJSON(http.MethodPatch, apiV1RepoPath(repo, ""), map[string]any{"private": true}, http.StatusOK, &edited)
	assert.True(t, edited.Private)
}

func TestAPIV1EditRepositoryForcePrivateFork(t *testing.T) {
	t.Parallel()

	admin := seedUser(t, CreateUserOptions{Admin: true})
	owner := seedUser(t, CreateUserOptions{})
	base := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true, Private: true})
	fork, _ := apiV1ForkRepository(t, base)
	adminClient := apiV1Client(t, admin)
	adminClient.baseURL = forcePrivateServerURL

	// A fork is never more visible than its private base repository, even for a
	// site admin, so the request is rejected instead of silently adjusted.
	status, body := adminClient.do(http.MethodPatch, apiV1RepoPath(fork, ""), map[string]any{"private": false})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "response: %s", body)
	got, err := getRepository(t, fork.ID)
	require.NoError(t, err)
	assert.True(t, got.IsPrivate)

	// Keeping the fork private is no change.
	var edited apiV1Repo
	adminClient.doJSON(http.MethodPatch, apiV1RepoPath(fork, ""), map[string]any{"private": true}, http.StatusOK, &edited)
	assert.True(t, edited.Private)
}

func TestAPIV1AdminEditRepository(t *testing.T) {
	t.Parallel()

	admin := apiV1Client(t, seedUser(t, CreateUserOptions{Admin: true}))
	nonAdmin := apiV1Client(t, seedUser(t, CreateUserOptions{}))
	owner := seedUser(t, CreateUserOptions{})
	repo := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true, Private: true})
	path := "/api/v1/admin/users/" + owner.Name + "/repos/" + repo.Name

	status, body := nonAdmin.do(http.MethodPatch, path, map[string]any{"description": "Edited"})
	assert.Equal(t, http.StatusForbidden, status, "edited by non-admin, response: %s", body)
	status, body = apiV1Client(t, owner).do(http.MethodPatch, path, map[string]any{"description": "Edited"})
	assert.Equal(t, http.StatusForbidden, status, "edited by the owner, response: %s", body)
	status, body = newClient(t).do(http.MethodPatch, path, map[string]any{"description": "Edited"})
	assert.Equal(t, http.StatusForbidden, status, "edited while unauthenticated, response: %s", body)

	var edited apiV1Repo
	admin.doJSON(http.MethodPatch, path, map[string]any{
		"description":    "Edited by an admin",
		"website":        "https://example.com",
		"private":        false,
		"default_branch": "main",
	}, http.StatusOK, &edited)
	assert.Equal(t, "Edited by an admin", edited.Description)
	assert.False(t, edited.Private)
	require.NotNil(t, edited.Permissions)
	assert.True(t, edited.Permissions.Admin)
	got, err := getRepository(t, repo.ID)
	require.NoError(t, err)
	assert.Equal(t, "Edited by an admin", got.Description)
	assert.Equal(t, "https://example.com", got.Website)
	assert.False(t, got.IsPrivate)

	t.Run("rename", func(t *testing.T) {
		newName := UniqueName("renamed-")
		admin.doJSON(http.MethodPatch, path, map[string]any{"name": newName}, http.StatusOK, &edited)
		assert.Equal(t, owner.Name+"/"+newName, edited.FullName)
		assert.DirExists(t, repox.RepositoryPath(owner.Name, newName))
		assert.NoDirExists(t, repox.RepositoryPath(repo.Owner, repo.Name))

		status, body := admin.do(http.MethodPatch, path, map[string]any{"description": "Old name"})
		assert.Equal(t, http.StatusNotFound, status, "old name, response: %s", body)
	})

	t.Run("not found", func(t *testing.T) {
		status, body := admin.do(http.MethodPatch, "/api/v1/admin/users/"+UniqueName("missing-")+"/repos/"+repo.Name, map[string]any{})
		assert.Equal(t, http.StatusNotFound, status, "missing user, response: %s", body)
		status, body = admin.do(http.MethodPatch, "/api/v1/admin/users/"+owner.Name+"/repos/"+UniqueName("missing-"), map[string]any{})
		assert.Equal(t, http.StatusNotFound, status, "missing repository, response: %s", body)
	})

	t.Run("validation", func(t *testing.T) {
		other := seedRepository(t, owner.ID, CreateRepositoryOptions{})
		status, body := admin.do(http.MethodPatch, "/api/v1/admin/users/"+owner.Name+"/repos/"+other.Name, map[string]any{"website": "javascript:alert(1)"})
		assert.Equal(t, http.StatusUnprocessableEntity, status, "response: %s", body)
	})

	t.Run("organization", func(t *testing.T) {
		org := orgSeed(t, owner.ID)
		orgRepo := seedRepository(t, org.ID, CreateRepositoryOptions{})
		admin.doJSON(http.MethodPatch, "/api/v1/admin/users/"+org.Name+"/repos/"+orgRepo.Name, map[string]any{"private": true}, http.StatusOK, &edited)
		assert.True(t, edited.Private)
		assert.Equal(t, org.Name, edited.Owner.UserName)
	})

	t.Run("password authentication", func(t *testing.T) {
		siteAdmin := seedUser(t, CreateUserOptions{Admin: true})
		repo := seedRepository(t, owner.ID, CreateRepositoryOptions{})
		basic := apiV1BasicClient(t, siteAdmin.Name, siteAdmin.Password)
		basic.doJSON(http.MethodPatch, "/api/v1/admin/users/"+owner.Name+"/repos/"+repo.Name, map[string]any{"description": "By password"}, http.StatusOK, &edited)
		assert.Equal(t, "By password", edited.Description)
	})
}
