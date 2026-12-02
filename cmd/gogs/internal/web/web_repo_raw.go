package web

import (
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/flamego/flamego"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/git"
	"gogs.io/gogs/internal/mimex"
	"gogs.io/gogs/internal/repox"
)

func getRepoRawFile(logger *logx.Logger, c flamego.Context, repoCtx *repoContext) {
	w := c.ResponseWriter()
	if !repoCtx.Viewer.CanRead() {
		writeErrorResponse(w, http.StatusNotFound, errors.New("repository does not exist"))
		return
	}

	owner := repoCtx.Owner
	repo := repoCtx.Repo
	rawRef := c.Param("ref")
	filepath := c.Param("filepath")

	ref, err := url.PathUnescape(rawRef)
	if err != nil {
		writeErrorResponse(w, http.StatusNotFound, errors.New("ref does not exist"))
		return
	}

	gitRepo, err := git.Open(repox.RepositoryPath(owner.Name, repo.Name))
	if err != nil {
		logger.Error("Failed to open repository", "ownerName", owner.Name, "repoName", repo.Name, "error", err)
		writeErrorResponse(w, http.StatusInternalServerError, errors.Wrap(err, "open repository"))
		return
	}

	commit, filepath, err := resolveRawFileRef(c.Request().Context(), gitRepo, ref, filepath)
	if err != nil {
		if git.IsErrRevisionNotExist(err) {
			writeErrorResponse(w, http.StatusNotFound, errors.New("ref does not exist"))
			return
		}
		logger.Error("Failed to resolve ref", "ref", ref, "ownerName", owner.Name, "repoName", repo.Name, "error", err)
		writeErrorResponse(w, http.StatusInternalServerError, errors.Wrap(err, "resolve ref"))
		return
	}

	serveRepoRawBlob(c, logger, owner.Name, repo.Name, commit, filepath)
}

func serveRepoRawBlob(c flamego.Context, logger *logx.Logger, ownerName, repoName string, commit *git.Commit, filepath string) {
	ctx := c.Request().Context()
	w := c.ResponseWriter()
	entry, err := commit.TreeEntry(ctx, filepath)
	if err != nil {
		if git.IsErrRevisionNotExist(err) {
			writeErrorResponse(w, http.StatusNotFound, errors.New("file does not exist"))
			return
		}
		logger.Error("Failed to get tree entry", "commitID", commit.ID, "path", filepath, "ownerName", ownerName, "repoName", repoName, "error", err)
		writeErrorResponse(w, http.StatusInternalServerError, errors.Wrap(err, "get tree entry"))
		return
	}
	// The content of a symlink is its target path, which is served instead of
	// following the link.
	if !entry.IsBlob() && !entry.IsExec() && !entry.IsSymlink() {
		writeErrorResponse(w, http.StatusNotFound, errors.New("file does not exist"))
		return
	}

	data, err := entry.Blob().Bytes(ctx)
	if err != nil {
		logger.Error("Failed to read blob", "commitID", commit.ID, "path", filepath, "error", err)
		writeErrorResponse(w, http.StatusInternalServerError, errors.Wrap(err, "read blob"))
		return
	}

	if pathCommit, err := commit.CommitByPath(ctx, git.CommitByRevisionOptions{Path: filepath}); err == nil && pathCommit != nil {
		w.Header().Set("Last-Modified", pathCommit.Committer.When.Format(http.TimeFormat))
	}

	render, _ := strconv.ParseBool(c.Query("render"))
	setRawFileHeaders(w, filepath, data, render)
	_, _ = w.Write(data)
}

func setRawFileHeaders(w http.ResponseWriter, filepath string, data []byte, render bool) {
	switch {
	case strings.EqualFold(path.Ext(filepath), ".svg"):
		// Serve SVG as an image so READMEs can show it, and sandbox it so its
		// scripts never run when it is opened directly.
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	case !mimex.IsText(data) && !mimex.IsImage(data):
		w.Header().Set("Content-Disposition", `attachment; filename="`+path.Base(filepath)+`"`)
		w.Header().Set("Content-Transfer-Encoding", "binary")
	case mimex.IsText(data) && (!conf.Repository.EnableRawFileRenderMode || !render):
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}

}
