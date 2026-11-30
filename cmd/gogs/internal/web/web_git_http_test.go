package web

import (
	stdctx "context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/flamego/flamego"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/auth"
	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/database"
)

func TestGitHTTPActionFromRoute(t *testing.T) {
	tests := []struct {
		name  string
		route string
		want  string
	}{
		{
			name:  "info refs",
			route: "/{owner}/{repo}/info/refs",
			want:  "info/refs",
		},
		{
			name:  "upload pack",
			route: "/{owner}/{repo}/git-upload-pack",
			want:  "git-upload-pack",
		},
		{
			name:  "receive pack",
			route: "/{owner}/{repo}/git-receive-pack",
			want:  "git-receive-pack",
		},
		{
			name:  "not under a repository",
			route: "/healthcheck",
			want:  "",
		},
		{
			name:  "not routed",
			route: "",
			want:  "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gitHTTPActionFromRoute(tc.route)
			assert.Equal(t, tc.want, got)
		})
	}
}

type publicRepoStore struct {
	gitHTTPStore
}

func (publicRepoStore) GetUserByUsername(_ stdctx.Context, username string) (*database.User, error) {
	if username == "alice" {
		return &database.User{ID: 1, Name: "alice"}, nil
	}
	return nil, database.ErrUserNotExist{}
}

func (publicRepoStore) GetRepositoryByName(_ stdctx.Context, _ int64, name string) (*database.Repository, error) {
	if name == "p" {
		return &database.Repository{ID: 1, OwnerID: 1, Name: "p"}, nil
	}
	return nil, database.ErrRepoNotExist{}
}

// A public repository is pulled from without credentials, and a push asks for
// them. However the path of the request is written, the routes of a push must
// not be served as a pull.
func TestHTTPContexter_pushAsksForCredentials(t *testing.T) {
	conf.SetMockAuth(t, conf.AuthOpts{})

	contexter := gitHTTPContexter(logx.NewNoopLogger(), publicRepoStore{})
	served := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusOK)
	}
	m := flamego.New()
	m.Group("/{owner}/{repo}", func() {
		m.Routes("/info/refs", "GET", contexter, served)
		m.Routes("/git-upload-pack", "POST", contexter, served)
		m.Routes("/git-receive-pack", "POST", contexter, served)
	})

	tests := []struct {
		name          string
		method        string
		target        string
		expStatusCode int
	}{
		{
			name:          "advertise refs for a pull",
			method:        "GET",
			target:        "/alice/p.git/info/refs?service=git-upload-pack",
			expStatusCode: http.StatusOK,
		},
		{
			name:          "pull",
			method:        "POST",
			target:        "/alice/p.git/git-upload-pack",
			expStatusCode: http.StatusOK,
		},
		{
			name:          "pull with a leading double slash",
			method:        "POST",
			target:        "//alice/p.git/git-upload-pack",
			expStatusCode: http.StatusOK,
		},
		{
			name:          "advertise refs for a push",
			method:        "GET",
			target:        "/alice/p.git/info/refs?service=git-receive-pack",
			expStatusCode: http.StatusUnauthorized,
		},
		{
			name:          "advertise refs without a service",
			method:        "GET",
			target:        "/alice/p.git/info/refs",
			expStatusCode: http.StatusUnauthorized,
		},
		{
			name:          "push",
			method:        "POST",
			target:        "/alice/p.git/git-receive-pack",
			expStatusCode: http.StatusUnauthorized,
		},
		{
			name:          "advertise refs for a push with a leading double slash",
			method:        "GET",
			target:        "//alice/p.git/info/refs?service=git-receive-pack",
			expStatusCode: http.StatusUnauthorized,
		},
		{
			name:          "push with a leading double slash",
			method:        "POST",
			target:        "//alice/p.git/git-receive-pack",
			expStatusCode: http.StatusUnauthorized,
		},
		{
			name:          "push with the repository name escaped twice",
			method:        "POST",
			target:        "/alice/p%252Egit/git-receive-pack",
			expStatusCode: http.StatusUnauthorized,
		},
		{
			name:          "push with the owner name escaped twice",
			method:        "POST",
			target:        "/%2561lice/p.git/git-receive-pack",
			expStatusCode: http.StatusUnauthorized,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(test.method, test.target, nil)
			rr := httptest.NewRecorder()
			m.ServeHTTP(rr, r)

			assert.Equal(t, test.expStatusCode, rr.Result().StatusCode)
		})
	}
}

type reverseProxyStore struct {
	gitHTTPStore
}

func (reverseProxyStore) GetUserByUsername(_ stdctx.Context, username string) (*database.User, error) {
	switch username {
	case "alice":
		return &database.User{ID: 1, Name: "alice"}, nil
	case "disabled":
		return &database.User{ID: 2, Name: "disabled", ProhibitLogin: true}, nil
	}
	return nil, database.ErrUserNotExist{}
}

func (reverseProxyStore) GetRepositoryByName(stdctx.Context, int64, string) (*database.Repository, error) {
	return &database.Repository{ID: 1, OwnerID: 1, Name: "p", IsPrivate: true}, nil
}

func (reverseProxyStore) CreateUser(stdctx.Context, string, string, database.CreateUserOptions) (*database.User, error) {
	return nil, database.ErrNameNotAllowed{}
}

func (reverseProxyStore) AuthenticateUser(stdctx.Context, string, string, int64) (*database.User, error) {
	return nil, auth.ErrBadCredentials{}
}

func (reverseProxyStore) GetAccessTokenBySHA1(stdctx.Context, string) (*database.AccessToken, error) {
	return nil, database.ErrAccessTokenNotExist{}
}

func TestHTTPContexter_reverseProxy(t *testing.T) {
	_, trusted, err := net.ParseCIDR("10.0.0.0/8")
	require.NoError(t, err)

	// The repository is private and the Basic credentials are wrong, so a
	// response other than 401 shows the header authenticated the request. The
	// header names a disabled user to stop before checking repository
	// permissions, which need the database.
	tests := []struct {
		name             string
		remoteAddr       string
		proxyUser        string
		autoRegistration bool
		expStatusCode    int
		expBody          string
	}{
		{
			name:          "header from trusted proxy goes before Basic authentication",
			remoteAddr:    "10.0.0.1:1234",
			proxyUser:     "disabled",
			expStatusCode: http.StatusForbidden,
			expBody:       "User account is disabled",
		},
		{
			name:          "header from trusted proxy names unknown user",
			remoteAddr:    "10.0.0.1:1234",
			proxyUser:     "ghost",
			expStatusCode: http.StatusNotFound,
		},
		{
			name:             "header from trusted proxy names a user that cannot be registered",
			remoteAddr:       "10.0.0.1:1234",
			proxyUser:        "ghost",
			autoRegistration: true,
			expStatusCode:    http.StatusNotFound,
		},
		{
			name:          "header from untrusted address is ignored",
			remoteAddr:    "192.0.2.1:1234",
			proxyUser:     "disabled",
			expStatusCode: http.StatusUnauthorized,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conf.SetMockAuth(t, conf.AuthOpts{
				EnableReverseProxyAuthentication:   true,
				EnableReverseProxyAutoRegistration: test.autoRegistration,
				ReverseProxyAuthenticationHeader:   "X-WEBAUTH-USER",
				TrustedProxyCIDRs:                  []*net.IPNet{trusted},
			})

			m := flamego.New()
			m.Get("/{owner}/{repo}/info/refs", gitHTTPContexter(logx.NewNoopLogger(), reverseProxyStore{}), func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusOK)
			})

			r := httptest.NewRequest("GET", "/alice/p.git/info/refs?service=git-upload-pack", nil)
			r.RemoteAddr = test.remoteAddr
			r.Header.Set("Authorization", "Basic dXNlcm5hbWU6cGFzc3dvcmQ=")
			r.Header.Set("X-WEBAUTH-USER", test.proxyUser)

			rr := httptest.NewRecorder()
			m.ServeHTTP(rr, r)

			resp := rr.Result()
			assert.Equal(t, test.expStatusCode, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, test.expBody, string(body))
		})
	}
}
