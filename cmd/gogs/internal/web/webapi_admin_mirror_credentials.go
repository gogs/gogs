package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/flamego/flamego"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/database"
)

type adminMirrorCredentialRepo struct {
	ID       int64  `json:"id"`
	Owner    string `json:"owner"`
	Name     string `json:"name"`
	FullName string `json:"fullName"`
	// Address is masked for display, e.g., "https://<credentials>@git.example.com/owner/repo.git".
	Address string `json:"address"`
}

type adminMirrorCredentialGroup struct {
	// ID is a stable hash of username, password and domain, so credentials never
	// appear in URLs or selection keys.
	ID        string                      `json:"id"`
	Username  string                      `json:"username"`
	Password  string                      `json:"password"`
	Domain    string                      `json:"domain"`
	RepoCount int                         `json:"repoCount"`
	OrgCount  int                         `json:"orgCount"`
	Repos     []adminMirrorCredentialRepo `json:"repos"`
}

type adminMirrorCredentials struct {
	Groups    []adminMirrorCredentialGroup `json:"groups"`
	Total     int                          `json:"total"`
	RepoCount int                          `json:"repoCount"`
}

// parseMirrorCredential reads the credentials and clone domain from the origin
// URL of a mirror. It reports ok=false when the address cannot be parsed as an
// HTTP(S) URL. Mirrors without credentials return empty username and password
// with ok=true so they can still be grouped and updated.
func parseMirrorCredential(rawAddr string) (username, password, domain string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(rawAddr))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", "", false
	}
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
	}
	return username, password, strings.ToLower(u.Host), true
}

// replaceMirrorCredential replaces only the userinfo of an existing mirror
// address, keeping its scheme, host, path and query unchanged.
func replaceMirrorCredential(rawAddr, username, password string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawAddr))
	if err != nil {
		return "", errors.Wrap(err, "parse mirror address")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("unsupported mirror scheme")
	}
	if u.Host == "" {
		return "", errors.New("mirror address has no host")
	}
	u.User = url.UserPassword(username, password)
	return u.String(), nil
}

func credentialGroupID(username, password, domain string) string {
	sum := sha256.Sum256([]byte(username + "\x00" + password + "\x00" + domain))
	return hex.EncodeToString(sum[:])[:16]
}

func getAdminMirrorCredentials(logger *logx.Logger, c flamego.Context) (statusCode int, resp *adminMirrorCredentials, err error) {
	ctx := c.Request().Context()
	repos, err := database.Handle.Repositories().ListMirrors(ctx)
	if err != nil {
		logger.Error("Failed to list mirror repositories", "error", err)
		return http.StatusInternalServerError, nil, errors.Wrap(err, "list mirror repositories")
	}
	if err = database.Handle.Repositories().LoadAttributes(ctx, repos...); err != nil {
		logger.Error("Failed to load repository attributes", "error", err)
		return http.StatusInternalServerError, nil, errors.Wrap(err, "load repository attributes")
	}

	type groupBuilder struct {
		group  adminMirrorCredentialGroup
		orgIDs map[int64]struct{}
	}
	byKey := make(map[string]*groupBuilder)
	for _, repo := range repos {
		mirror := &database.Mirror{Repo: repo}
		rawAddr := mirror.RawAddress()
		username, password, domain, ok := parseMirrorCredential(rawAddr)
		if !ok {
			logger.Warn("Unsupported mirror address", "repoID", repo.ID, "address", database.HandleMirrorCredentials(rawAddr, true))
		}
		key := username + "\x00" + password + "\x00" + domain
		gb := byKey[key]
		if gb == nil {
			gb = &groupBuilder{
				group: adminMirrorCredentialGroup{
					ID:       credentialGroupID(username, password, domain),
					Username: username,
					Password: password,
					Domain:   domain,
					Repos:    make([]adminMirrorCredentialRepo, 0, 1),
				},
				orgIDs: make(map[int64]struct{}),
			}
			byKey[key] = gb
		}

		owner := ""
		if repo.Owner != nil {
			owner = repo.Owner.Name
			if repo.Owner.IsOrganization() {
				gb.orgIDs[repo.Owner.ID] = struct{}{}
			}
		}
		gb.group.Repos = append(gb.group.Repos, adminMirrorCredentialRepo{
			ID:       repo.ID,
			Owner:    owner,
			Name:     repo.Name,
			FullName: repo.FullName(),
			Address:  database.HandleMirrorCredentials(rawAddr, true),
		})
	}

	groups := make([]adminMirrorCredentialGroup, 0, len(byKey))
	for _, gb := range byKey {
		gb.group.RepoCount = len(gb.group.Repos)
		gb.group.OrgCount = len(gb.orgIDs)
		groups = append(groups, gb.group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Domain != groups[j].Domain {
			return groups[i].Domain < groups[j].Domain
		}
		if groups[i].Username != groups[j].Username {
			return groups[i].Username < groups[j].Username
		}
		return groups[i].ID < groups[j].ID
	})
	return http.StatusOK, &adminMirrorCredentials{
		Groups:    groups,
		Total:     len(groups),
		RepoCount: len(repos),
	}, nil
}

type adminMirrorCredentialsUpdateRequest struct {
	RepoIDs  []int64 `json:"repoIDs" validate:"required,min=1,dive,min=1"`
	Username string  `json:"username" validate:"required,max=255"`
	Password string  `json:"password" validate:"required,max=1024"`
}

type adminMirrorCredentialUpdateFailure struct {
	RepoID int64  `json:"repoID"`
	Error  string `json:"error"`
}

type adminMirrorCredentialsUpdateResult struct {
	Updated []int64                              `json:"updated"`
	Failed  []adminMirrorCredentialUpdateFailure `json:"failed"`
}

func postAdminMirrorCredentialsUpdate(logger *logx.Logger, c flamego.Context, admin *database.User, req adminMirrorCredentialsUpdateRequest) (statusCode int, resp any, err error) {
	ctx := c.Request().Context()
	result := &adminMirrorCredentialsUpdateResult{
		Updated: make([]int64, 0, len(req.RepoIDs)),
		Failed:  make([]adminMirrorCredentialUpdateFailure, 0),
	}
	repos := database.Handle.Repositories()
	seen := make(map[int64]struct{}, len(req.RepoIDs))
	for _, repoID := range req.RepoIDs {
		if _, exists := seen[repoID]; exists {
			continue
		}
		seen[repoID] = struct{}{}

		repo, err := repos.GetByID(ctx, repoID)
		if err != nil {
			reason := "repository not found"
			if !database.IsErrRepoNotExist(err) {
				logger.Error("Failed to get repository", "repoID", repoID, "error", err)
				reason = "failed to load repository"
			}
			result.Failed = append(result.Failed, adminMirrorCredentialUpdateFailure{RepoID: repoID, Error: reason})
			continue
		}
		if !repo.IsMirror {
			result.Failed = append(result.Failed, adminMirrorCredentialUpdateFailure{RepoID: repoID, Error: "repository is not a mirror"})
			continue
		}
		if err = repos.LoadAttributes(ctx, repo); err != nil {
			logger.Error("Failed to load repository attributes", "repoID", repoID, "error", err)
			result.Failed = append(result.Failed, adminMirrorCredentialUpdateFailure{RepoID: repoID, Error: "failed to load repository"})
			continue
		}

		mirror := &database.Mirror{Repo: repo}
		newAddr, err := replaceMirrorCredential(mirror.RawAddress(), req.Username, req.Password)
		if err != nil {
			logger.Error("Failed to build mirror address", "repoID", repoID, "error", err)
			result.Failed = append(result.Failed, adminMirrorCredentialUpdateFailure{RepoID: repoID, Error: "unsupported mirror address"})
			continue
		}
		if err = mirror.SaveAddress(ctx, newAddr); err != nil {
			logger.Error("Failed to save mirror address", "repoID", repoID, "error", err)
			result.Failed = append(result.Failed, adminMirrorCredentialUpdateFailure{RepoID: repoID, Error: "failed to save mirror address"})
			continue
		}
		result.Updated = append(result.Updated, repoID)
	}
	logger.Debug("Mirror credentials updated by admin", "adminName", admin.Name, "updated", len(result.Updated), "failed", len(result.Failed))
	return http.StatusOK, result, nil
}
