package web

import (
	"context"
	"strings"

	"github.com/cockroachdb/errors"

	"gogs.io/gogs/internal/database"
	"gogs.io/gogs/internal/git"
	"gogs.io/gogs/internal/lazyregexp"
	"gogs.io/gogs/internal/repox"
)

var commitIDPattern = lazyregexp.New(`^[0-9a-f]{7,64}$`)

// compareRangeRoute matches the "{before}...{after}" segment of compare routes
// for SHA-1 and SHA-256 commit IDs. Flamego binds parameters by submatch
// position, so the patterns must not contain capture groups.
const compareRangeRoute = "{before: /[0-9a-f]{40}|[0-9a-f]{64}/}...{after: /[0-9a-f]{40}|[0-9a-f]{64}/}"

// repoRef is a branch, a tag or a commit of a repository, and the path after
// it in a route.
type repoRef struct {
	Name string
	// Type is "branch", "tag" or "commit".
	Type   string
	Commit *git.Commit
	Path   string
}

// resolveRepoRef keeps the shortest matching ref for existing URLs. A tag
// chosen explicitly in the UI can share a name or a prefix with a branch.
func resolveRepoRef(ctx context.Context, repo *database.Repository, gitRepo *git.Repository, routePath string) (*repoRef, error) {
	routePath = strings.Trim(routePath, "/")
	if routePath == "" {
		return defaultRepoRef(ctx, repo, gitRepo)
	}
	if path, ok := strings.CutPrefix(routePath, repox.TagRoutePrefix); ok {
		return matchRepoRef(ctx, gitRepo, path, true)
	}
	ref, err := matchRepoRef(ctx, gitRepo, routePath, false)
	if err != nil || ref != nil {
		return ref, err
	}
	first, rest, _ := strings.Cut(routePath, "/")
	if !commitIDPattern.MatchString(first) {
		return nil, nil
	}
	commit, err := gitRepo.CatFileCommit(ctx, first)
	if git.IsErrRevisionNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "get commit")
	}
	return &repoRef{Name: commit.ID.String(), Type: "commit", Commit: commit, Path: rest}, nil
}

func defaultRepoRef(ctx context.Context, repo *database.Repository, gitRepo *git.Repository) (*repoRef, error) {
	name := repo.DefaultBranch
	if !gitRepo.HasBranch(ctx, name) {
		branches, err := gitRepo.Branches(ctx)
		if err != nil {
			return nil, errors.Wrap(err, "list branches")
		} else if len(branches) == 0 {
			return nil, nil
		}
		name = branches[0]
	}
	commit, err := gitRepo.BranchCommit(ctx, name)
	if err != nil {
		return nil, errors.Wrap(err, "get branch commit")
	}
	return &repoRef{Name: name, Type: "branch", Commit: commit}, nil
}

func matchRepoRef(ctx context.Context, gitRepo *git.Repository, path string, tagsOnly bool) (*repoRef, error) {
	parts := strings.Split(path, "/")
	for i := range parts {
		name := strings.Join(parts[:i+1], "/")
		var commit *git.Commit
		var err error
		typ := "tag"
		switch {
		case !tagsOnly && gitRepo.HasBranch(ctx, name):
			typ = "branch"
			commit, err = gitRepo.BranchCommit(ctx, name)
		case gitRepo.HasTag(ctx, name):
			commit, err = gitRepo.TagCommit(ctx, name)
		default:
			continue
		}
		if err != nil {
			return nil, errors.Wrapf(err, "get commit of %s %q", typ, name)
		}
		if tagsOnly {
			name = repox.TagRoutePrefix + name
		}
		return &repoRef{Name: name, Type: typ, Commit: commit, Path: strings.Join(parts[i+1:], "/")}, nil
	}
	return nil, nil
}

func resolveRawFileRef(ctx context.Context, gitRepo *git.Repository, name, path string) (*git.Commit, string, error) {
	if name == strings.TrimSuffix(repox.TagRoutePrefix, "/") {
		ref, err := matchRepoRef(ctx, gitRepo, path, true)
		if err != nil {
			return nil, "", err
		}
		if ref != nil {
			return ref.Commit, ref.Path, nil
		}
	}
	commit, err := resolveRef(ctx, gitRepo, name)
	return commit, path, err
}

// resolveRef resolves ref as a commit SHA, then a branch name, then a tag
// name, in that order. A branch and tag of the same name resolve to the branch.
func resolveRef(ctx context.Context, gitRepo *git.Repository, ref string) (*git.Commit, error) {
	commit, err := gitRepo.CatFileCommit(ctx, ref)
	if err == nil {
		return commit, nil
	}
	if !git.IsErrRevisionNotExist(err) {
		return nil, errors.Wrap(err, "cat-file commit")
	}
	commit, err = gitRepo.BranchCommit(ctx, ref)
	if err == nil {
		return commit, nil
	}
	if !git.IsErrRevisionNotExist(err) {
		return nil, errors.Wrap(err, "get branch commit")
	}
	commit, err = gitRepo.TagCommit(ctx, ref)
	if err != nil {
		return nil, errors.Wrap(err, "get tag commit")
	}
	return commit, nil
}
