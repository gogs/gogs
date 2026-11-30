package integrationtests

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A user who can only read a private repository must not be able to push to it
// over HTTP, however the path of the remote URL is written. The router also
// matches paths with a leading double slash, or with a part of the owner or
// repository name escaped twice.
func TestGitPushWithReadAccess(t *testing.T) {
	t.Parallel()

	owner := seedUser(t, CreateUserOptions{})
	reader := seedUser(t, CreateUserOptions{})
	repo := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true, Private: true})
	status, body := apiV1Client(t, owner).do(http.MethodPut, apiV1RepoPath(repo, "/collaborators/"+reader.Name), map[string]any{"permission": "read"})
	require.Equal(t, http.StatusNoContent, status, "response: %s", body)
	head := gitMainOnDisk(t, repo)

	// The remote URLs are put together by hand to keep their paths as written.
	base := strings.Replace(serverURL, "://", "://"+url.UserPassword(reader.Name, reader.Password).String()+"@", 1)
	base = strings.TrimSuffix(base, "/")

	// The user can read the repository.
	dir := gitClone(t, base+"/"+repo.Owner+"/"+repo.Name+".git")
	require.Equal(t, head, gitRun(t, dir, "rev-parse", "HEAD"))
	gitCommitFile(t, dir, UniqueName("file-")+".txt")

	tests := []struct {
		name string
		path string
	}{
		{
			name: "path as usual",
			path: "/" + repo.Owner + "/" + repo.Name + ".git",
		},
		{
			name: "leading double slash",
			path: "//" + repo.Owner + "/" + repo.Name + ".git",
		},
		{
			name: "repository name escaped twice",
			path: "/" + repo.Owner + "/" + repo.Name + "%252Egit",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			out, err := gitCommand(dir, "push", base+test.path, "HEAD:main").CombinedOutput()
			require.Error(t, err, "push succeeded: %s", out)
			assert.Equal(t, head, gitMainOnDisk(t, repo))
		})
	}
}
