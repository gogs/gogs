package integrationtests

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gogs.io/gogs/internal/database"
)

func TestMigrateSelfSignedTLS(t *testing.T) {
	t.Parallel()

	targetURL, err := url.Parse(serverURL)
	require.NoError(t, err)
	tlsProxy := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(targetURL))
	t.Cleanup(tlsProxy.Close)

	owner := seedUser(t, CreateUserOptions{})
	u := seedUser(t, CreateUserOptions{})
	source := seedRepository(t, owner.ID, CreateRepositoryOptions{AutoInit: true})
	branch := repoSettingsDefaultBranch(t, source)
	sourceHTTPS := tlsProxy.URL + "/" + source.Owner + "/" + source.Name + ".git"

	c := authenticatedClient(t, u)
	api := apiV1Client(t, u)

	t.Run("rejected without skipTLSVerify and credentials are masked", func(t *testing.T) {
		name := UniqueName("tls-fail-")
		status, body := c.do(http.MethodPost, "/api/web/repo/migrate", map[string]any{
			"cloneAddr":    sourceHTTPS,
			"authUsername": owner.Name,
			"authPassword": "super-secret-password",
			"name":         name,
		})
		require.Equal(t, http.StatusBadGateway, status, "response: %s", body)
		fieldErr := repoSettingsFieldError(t, body, "cloneAddr")
		assert.Contains(t, fieldErr, "TLS certificate verification failed")
		assert.NotContains(t, fieldErr, "super-secret-password")
		assert.NotContains(t, string(body), "super-secret-password")
		_, err := getRepositoryByName(t, u.ID, name)
		assert.True(t, database.IsErrRepoNotExist(err))

		apiName := UniqueName("tls-api-fail-")
		status, body = api.do(http.MethodPost, "/api/v1/repos/migrate", map[string]any{
			"clone_addr":    sourceHTTPS,
			"auth_username": owner.Name,
			"auth_password": "super-secret-password",
			"uid":           u.ID,
			"repo_name":     apiName,
		})
		require.Equal(t, http.StatusBadGateway, status, "response: %s", body)
		assert.NotContains(t, string(body), "super-secret-password")
		_, err = getRepositoryByName(t, u.ID, apiName)
		assert.True(t, database.IsErrRepoNotExist(err))
	})

	t.Run("non-mirror migration with skipTLSVerify cleans up http.sslVerify", func(t *testing.T) {
		name := UniqueName("tls-migrated-")
		var created repoSettingsCreated
		c.doJSON(http.MethodPost, "/api/web/repo/migrate", map[string]any{
			"cloneAddr":     sourceHTTPS,
			"skipTLSVerify": true,
			"name":          name,
		}, http.StatusCreated, &created)

		migrated, err := getRepositoryByName(t, u.ID, created.Name)
		require.NoError(t, err)
		assert.False(t, migrated.IsMirror)
		repo := &Repository{ID: migrated.ID, Owner: u.Name, Name: migrated.Name}
		assert.Equal(t, repoSettingsHead(t, source, branch), repoSettingsHead(t, repo, branch))

		rawCfg, err := os.ReadFile(migrated.GitConfigPath())
		require.NoError(t, err)
		assert.NotContains(t, strings.ToLower(string(rawCfg)), "sslverify")
	})

	t.Run("mirror migration and sync over self-signed TLS (web API and API v1)", func(t *testing.T) {
		apiMirrorName := UniqueName("tls-api-mirror-")
		var apiCreated apiV1Repo
		api.doJSON(http.MethodPost, "/api/v1/repos/migrate", map[string]any{
			"clone_addr":      sourceHTTPS,
			"skip_tls_verify": true,
			"uid":             u.ID,
			"repo_name":       apiMirrorName,
			"mirror":          true,
		}, http.StatusCreated, &apiCreated)
		assert.True(t, apiCreated.Mirror)

		mirrorName := UniqueName("tls-mirror-")
		var created repoSettingsCreated
		c.doJSON(http.MethodPost, "/api/web/repo/migrate", map[string]any{
			"cloneAddr":     sourceHTTPS,
			"skipTLSVerify": true,
			"name":          mirrorName,
			"mirror":        true,
		}, http.StatusCreated, &created)

		migrated, err := getRepositoryByName(t, u.ID, created.Name)
		require.NoError(t, err)
		mirror := &Repository{ID: migrated.ID, Owner: u.Name, Name: migrated.Name}

		var settings struct {
			Mirror *struct {
				Address       string `json:"address"`
				Interval      int    `json:"interval"`
				EnablePrune   bool   `json:"enablePrune"`
				SkipTLSVerify bool   `json:"skipTLSVerify"`
			} `json:"mirror"`
		}
		c.doJSON(http.MethodGet, repoSettingsAPIPath(mirror, "/settings"), nil, http.StatusOK, &settings)
		require.NotNil(t, settings.Mirror)
		assert.True(t, settings.Mirror.SkipTLSVerify)

		// Syncing fetches a new commit from the self-signed HTTPS upstream.
		mirrorPath := database.RepoPath(mirror.Owner, mirror.Name)
		commit := repoSettingsAddCommit(t, source, branch, "Over self-signed TLS")
		status, body := c.do(http.MethodPost, repoSettingsAPIPath(mirror, "/settings/mirror/sync"), repoSettingsNoBody)
		require.Equal(t, http.StatusAccepted, status, "response: %s", body)
		require.Eventually(t, func() bool {
			out, err := exec.Command("git", "-C", mirrorPath, "rev-parse", "refs/heads/"+branch).Output()
			return err == nil && strings.TrimSpace(string(out)) == commit
		}, 30*time.Second, 200*time.Millisecond, "self-signed TLS mirror did not sync")

		// Re-enabling TLS verification in mirror settings removes sslVerify=false.
		status, body = c.do(http.MethodPut, repoSettingsAPIPath(mirror, "/settings/mirror"), map[string]any{
			"address":       sourceHTTPS,
			"interval":      24,
			"enablePrune":   true,
			"skipTLSVerify": false,
		})
		require.Equal(t, http.StatusNoContent, status, "response: %s", body)

		c.doJSON(http.MethodGet, repoSettingsAPIPath(mirror, "/settings"), nil, http.StatusOK, &settings)
		require.NotNil(t, settings.Mirror)
		assert.False(t, settings.Mirror.SkipTLSVerify)
	})
}
