package v1

import "gogs.io/gogs/internal/database"

func adminCreateRepo(c *apiContext, form createRepoRequest) {
	owner := getUserByParams(c)
	if c.Written() {
		return
	}

	createUserRepo(c, owner, form)
}

func adminEditRepo(c *apiContext, form editRepoRequest) {
	owner := getUserByParams(c)
	if c.Written() {
		return
	}

	// Site admins have full access to every repository.
	c.Repo.Owner = owner
	c.Repo.AccessMode = database.AccessModeOwner
	editRepo(c, form)
}
