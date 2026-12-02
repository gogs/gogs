package git

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/lazyregexp"
)

var scpSyntax = lazyregexp.New(`^([a-zA-Z0-9_]+@)?([a-zA-Z0-9._-]+):(.*)$`)

// InferSubmoduleURL infers the commit's web URL from a submodule's clone URL.
// Relative paths use the current repository's web URL as their base.
func InferSubmoduleURL(baseURL string, mod *Submodule) string {
	raw := strings.TrimSuffix(strings.TrimSuffix(mod.URL, "/"), ".git")
	if strings.HasPrefix(raw, "../") {
		return fmt.Sprintf("%s/%s/commit/%s", strings.TrimSuffix(baseURL, "/"), raw, mod.Commit)
	}

	remote, err := parseSubmoduleRemote(raw)
	if err != nil {
		return mod.URL
	}
	switch remote.Scheme {
	case "http", "https":
		raw = remote.String()
	case "ssh":
		raw = sshSubmoduleWebURL(remote)
	default:
		return raw
	}
	return fmt.Sprintf("%s/commit/%s", raw, mod.Commit)
}

func parseSubmoduleRemote(raw string) (*url.URL, error) {
	remote, err := url.Parse(raw)
	if err == nil {
		return remote, nil
	}
	match := scpSyntax.FindStringSubmatch(raw)
	if match == nil {
		return nil, err
	}
	remote = &url.URL{Scheme: "ssh", Host: match[2], Path: match[3]}
	if match[1] != "" {
		remote.User = url.User(strings.TrimSuffix(match[1], "@"))
	}
	return remote, nil
}

func sshSubmoduleWebURL(remote *url.URL) string {
	if root := localSubmoduleWebRoot(remote); root != nil {
		return root.JoinPath(strings.TrimPrefix(remote.EscapedPath(), "/")).String()
	}
	webURL := url.URL{
		Scheme:  "http",
		Host:    strings.TrimSuffix(remote.Host, ":"+remote.Port()),
		Path:    remote.Path,
		RawPath: remote.RawPath,
	}
	return webURL.String()
}

func localSubmoduleWebRoot(remote *url.URL) *url.URL {
	port := remote.Port()
	if port == "" {
		port = "22"
	}
	if !strings.EqualFold(remote.Hostname(), strings.Trim(conf.SSH.Domain, "[]")) || port != strconv.Itoa(conf.SSH.Port) {
		return nil
	}
	if user := remote.User.Username(); user != "" && user != conf.App.RunUser {
		return nil
	}
	// A Gogs SSH clone path consists of the owner and repository. Other paths
	// on the same host can belong to another service.
	parts := strings.Split(strings.Trim(remote.Path, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[0] == "." || parts[0] == ".." || parts[1] == "." || parts[1] == ".." {
		return nil
	}
	public, err := url.Parse(conf.Server.ExternalURL)
	if err != nil || public.Host == "" || (public.Scheme != "https" && public.Scheme != "http") {
		return nil
	}
	return &url.URL{Scheme: public.Scheme, Host: public.Host, Path: public.Path, RawPath: public.RawPath}
}
