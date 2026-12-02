package git

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"gogs.io/gogs/internal/conf"
)

func TestInferSubmoduleURLOnThisInstance(t *testing.T) {
	oldRoot, oldDomain, oldPort, oldUser := conf.Server.ExternalURL, conf.SSH.Domain, conf.SSH.Port, conf.App.RunUser
	t.Cleanup(func() {
		conf.Server.ExternalURL, conf.SSH.Domain, conf.SSH.Port, conf.App.RunUser = oldRoot, oldDomain, oldPort, oldUser
	})
	conf.App.RunUser = "git"

	for _, test := range []struct {
		name, root, sshDomain, remote, want string
		sshPort                             int
	}{
		{"reported explicit SSH port", "https://try.gogs.io/", "try.gogs.io", "ssh://git@try.gogs.io:22/c29316/myyy.git", "https://try.gogs.io/c29316/myyy/commit/abc", 22},
		{"reported implicit SSH port", "https://try.gogs.io/", "try.gogs.io", "ssh://git@try.gogs.io/c29316/myyy.git", "https://try.gogs.io/c29316/myyy/commit/abc", 22},
		{"separate SSH host and web mount", "https://web.example:8443/gogs/", "ssh.example", "ssh://git@SSH.EXAMPLE:2222/team/r%23d.git", "https://web.example:8443/gogs/team/r%23d/commit/abc", 2222},
		{"SCP syntax", "https://web.example/scm/", "ssh.example", "git@ssh.example:team/project.git", "https://web.example/scm/team/project/commit/abc", 22},
		{"numeric SCP namespace", "https://web.example/scm/", "ssh.example", "git@ssh.example:22/project.git", "https://web.example/scm/22/project/commit/abc", 22},
		{"same host other SSH port", "https://web.example/scm/", "ssh.example", "ssh://git@ssh.example:2200/team/project.git", "http://ssh.example/team/project/commit/abc", 22},
		{"different SSH user", "https://web.example/scm/", "ssh.example", "ssh://other@ssh.example/team/project.git", "http://ssh.example/team/project/commit/abc", 22},
	} {
		t.Run(test.name, func(t *testing.T) {
			conf.Server.ExternalURL, conf.SSH.Domain, conf.SSH.Port = test.root, test.sshDomain, test.sshPort
			mod := &Submodule{URL: test.remote, Commit: "abc"}
			assert.Equal(t, test.want, InferSubmoduleURL("/gogs/owner/repo", mod))
		})
	}
}
