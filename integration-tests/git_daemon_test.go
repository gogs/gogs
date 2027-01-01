package integrationtests

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gitDaemonURL(repo *Repository, suffix string) string {
	return fmt.Sprintf("git://127.0.0.1:%d/%s/%s%s.git", gitPort, repo.Owner, repo.Name, suffix)
}

func TestGitProtocolClone(t *testing.T) {
	t.Parallel()

	owner := seedUser(t, CreateUserOptions{})
	publicRepo := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true})
	privateRepo := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true, Private: true})
	head := gitMainOnDisk(t, publicRepo)

	t.Run("public repository clone and protocol version 2", func(t *testing.T) {
		remoteURL := gitDaemonURL(publicRepo, "")
		dir := gitClone(t, remoteURL)
		assert.Equal(t, head, gitRun(t, dir, "rev-parse", "HEAD"))

		cmd := gitCommand(t.TempDir(), "-c", "protocol.version=2", "ls-remote", remoteURL, "refs/heads/main")
		cmd.Env = append(cmd.Env, "GIT_TRACE_PACKET=1")
		trace, err := cmd.CombinedOutput()
		require.NoError(t, err, "ls-remote: %s", trace)
		assert.Contains(t, string(trace), "< version 2")
		assert.Contains(t, string(trace), head+"\trefs/heads/main")
	})

	t.Run("push over git protocol is rejected", func(t *testing.T) {
		remoteURL := gitDaemonURL(publicRepo, "")
		dir := gitClone(t, remoteURL)
		gitCommitFile(t, dir, UniqueName("file-")+".txt")

		out, err := gitCommand(dir, "push", "origin", "main").CombinedOutput()
		require.Error(t, err, "push succeeded: %s", out)
		assert.Contains(t, string(out), "Unsupported service")
		assert.Equal(t, head, gitMainOnDisk(t, publicRepo))
	})

	t.Run("private repository and missing repository are rejected", func(t *testing.T) {
		for _, target := range []*Repository{
			privateRepo,
			{Owner: owner.Name, Name: UniqueName("missing-")},
		} {
			out, err := gitCommand(t.TempDir(), "clone", gitDaemonURL(target, ""), "clone").CombinedOutput()
			require.Error(t, err, "clone succeeded: %s", out)
			assert.Contains(t, string(out), "Repository does not exist or you do not have access")
		}
	})

	t.Run("clone links expose git URL only when anonymously accessible", func(t *testing.T) {
		ownerClient := newClient(t)
		ownerClient.signIn(owner)

		type cloneLinksResp struct {
			CloneLinks struct {
				HTTPS string `json:"https"`
				SSH   string `json:"ssh"`
				Git   string `json:"git"`
			} `json:"cloneLinks"`
		}

		var pubHeader cloneLinksResp
		ownerClient.doJSON(http.MethodGet, "/api/web/"+publicRepo.Owner+"/"+publicRepo.Name+"/header", nil, http.StatusOK, &pubHeader)
		assert.Equal(t, gitDaemonURL(publicRepo, ""), pubHeader.CloneLinks.Git)

		var privHeader cloneLinksResp
		ownerClient.doJSON(http.MethodGet, "/api/web/"+privateRepo.Owner+"/"+privateRepo.Name+"/header", nil, http.StatusOK, &privHeader)
		assert.Empty(t, privHeader.CloneLinks.Git)

		apiClient := apiV1Client(t, owner)
		var pubAPI struct {
			GitURL string `json:"git_url"`
		}
		apiClient.doJSON(http.MethodGet, "/api/v1/repos/"+publicRepo.Owner+"/"+publicRepo.Name, nil, http.StatusOK, &pubAPI)
		assert.Equal(t, gitDaemonURL(publicRepo, ""), pubAPI.GitURL)

		var privAPI struct {
			GitURL string `json:"git_url"`
		}
		apiClient.doJSON(http.MethodGet, "/api/v1/repos/"+privateRepo.Owner+"/"+privateRepo.Name, nil, http.StatusOK, &privAPI)
		assert.Empty(t, privAPI.GitURL)
	})

	t.Run("wiki clone over git protocol respects wiki visibility", func(t *testing.T) {
		ownerClient := newClient(t)
		ownerClient.signIn(owner)

		seedWikiPage := func(t *testing.T, repo *Repository) {
			t.Helper()
			status, body := ownerClient.do(http.MethodPost, "/api/web/"+repo.Owner+"/"+repo.Name+"/wiki", map[string]any{
				"title":   "Home",
				"content": "# Wiki Home\n",
				"message": "Create Home page",
			})
			require.Equal(t, http.StatusCreated, status, "create wiki: %s", body)
		}

		seedWikiPage(t, publicRepo)
		pubWikiURL := gitDaemonURL(publicRepo, ".wiki")
		pubWikiDir := filepath.Join(t.TempDir(), "pub-wiki")
		gitRun(t, filepath.Dir(pubWikiDir), "clone", pubWikiURL, pubWikiDir)

		var pubWiki struct {
			CloneLinks struct {
				Git string `json:"git"`
			} `json:"cloneLinks"`
		}
		ownerClient.doJSON(http.MethodGet, "/api/web/"+publicRepo.Owner+"/"+publicRepo.Name+"/wiki?page=Home", nil, http.StatusOK, &pubWiki)
		assert.Equal(t, pubWikiURL, pubWiki.CloneLinks.Git)

		// Private repository wiki is rejected until AllowPublicWiki is enabled.
		seedWikiPage(t, privateRepo)
		privWikiURL := gitDaemonURL(privateRepo, ".wiki")
		out, err := gitCommand(t.TempDir(), "clone", privWikiURL, "priv-wiki").CombinedOutput()
		require.Error(t, err, "private wiki clone succeeded: %s", out)

		var privWiki struct {
			CloneLinks struct {
				Git string `json:"git"`
			} `json:"cloneLinks"`
		}
		ownerClient.doJSON(http.MethodGet, "/api/web/"+privateRepo.Owner+"/"+privateRepo.Name+"/wiki?page=Home", nil, http.StatusOK, &privWiki)
		assert.Empty(t, privWiki.CloneLinks.Git)

		repoVisibilityPutPublicAccess(t, ownerClient, privateRepo, true, false)
		allowedWikiDir := filepath.Join(t.TempDir(), "allowed-wiki")
		gitRun(t, filepath.Dir(allowedWikiDir), "clone", privWikiURL, allowedWikiDir)

		ownerClient.doJSON(http.MethodGet, "/api/web/"+privateRepo.Owner+"/"+privateRepo.Name+"/wiki?page=Home", nil, http.StatusOK, &privWiki)
		assert.Equal(t, privWikiURL, privWiki.CloneLinks.Git)
	})
}
