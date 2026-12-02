package repox

import (
	"context"
	"strings"

	"github.com/cockroachdb/errors"

	"gogs.io/gogs/internal/git"
)

// TagRoutePrefix starts a web route pinned to the tag namespace. A tilde is
// forbidden in Git ref names, so existing branch and tag URLs stay unambiguous.
const TagRoutePrefix = "~tag/"

func archiveCommit(ctx context.Context, repo *git.Repository, ref string) (*git.Commit, string, error) {
	name, explicitTag := strings.CutPrefix(ref, TagRoutePrefix)
	if !explicitTag && repo.HasBranch(ctx, name) {
		commit, err := repo.BranchCommit(ctx, name)
		return commit, name, errors.Wrap(err, "get branch commit")
	}
	if repo.HasTag(ctx, name) {
		commit, err := repo.TagCommit(ctx, name)
		return commit, name, errors.Wrap(err, "get tag commit")
	}
	if !explicitTag && len(name) >= 7 && len(name) <= 64 {
		commit, err := repo.CatFileCommit(ctx, name)
		if err != nil {
			return nil, "", archiveNotExistError{errors.Wrapf(err, "get commit %q", name)}
		}
		return commit, name, nil
	}
	return nil, "", archiveNotExistError{errors.Newf("unknown reference %q", ref)}
}
