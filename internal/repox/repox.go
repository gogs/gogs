package repox

import (
	"fmt"
	"path/filepath"
	"strings"

	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/pathx"
)

// CloneLink represents different types of clone URLs of repository.
type CloneLink struct {
	SSH   string
	HTTPS string
	Git   string
}

// NewCloneLink returns clone URLs using given owner and repository name.
func NewCloneLink(owner, repo string, isWiki bool) *CloneLink {
	if isWiki {
		repo += ".wiki"
	}

	cl := new(CloneLink)
	if conf.SSH.Port != 22 {
		cl.SSH = fmt.Sprintf("ssh://%s@%s:%d/%s/%s.git", conf.App.RunUser, conf.SSH.Domain, conf.SSH.Port, owner, repo)
	} else {
		cl.SSH = fmt.Sprintf("%s@%s:%s/%s.git", conf.App.RunUser, conf.SSH.Domain, owner, repo)
	}
	cl.HTTPS = HTTPSCloneURL(owner, repo)
	if conf.GitServer.Enabled {
		cl.Git = GitCloneURL(owner, repo)
	}
	return cl
}

// HTTPSCloneURL returns HTTPS clone URL using given owner and repository name.
func HTTPSCloneURL(owner, repo string) string {
	return fmt.Sprintf("%s%s/%s.git", conf.Server.ExternalURL, owner, repo)
}

// GitCloneURL returns git:// clone URL using given owner and repository name.
func GitCloneURL(owner, repo string) string {
	if conf.GitServer.Port != 0 && conf.GitServer.Port != 9418 {
		return fmt.Sprintf("git://%s:%d/%s/%s.git", conf.GitServer.Domain, conf.GitServer.Port, owner, repo)
	}
	return fmt.Sprintf("git://%s/%s/%s.git", conf.GitServer.Domain, owner, repo)
}

// HTMLURL returns HTML URL using given owner and repository name.
func HTMLURL(owner, repo string) string {
	return conf.Server.ExternalURL + owner + "/" + repo
}

// CompareCommitsPath returns the comparison path using given owner, repository,
// and commit IDs.
func CompareCommitsPath(owner, repo, oldCommitID, newCommitID string) string {
	return fmt.Sprintf("%s/%s/compare/%s...%s", owner, repo, oldCommitID, newCommitID)
}

// UserPath returns the absolute path for storing user repositories.
func UserPath(user string) string {
	// 🚨 SECURITY: Prevent path traversal in user name.
	return filepath.Join(conf.Repository.Root, pathx.Clean(strings.ToLower(user)))
}

// RepositoryPath returns the absolute path using given user and repository
// name.
func RepositoryPath(owner, repo string) string {
	// 🚨 SECURITY: Prevent path traversal in repository name.
	return filepath.Join(UserPath(owner), pathx.Clean(strings.ToLower(repo))+".git")
}
