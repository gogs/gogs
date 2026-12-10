package git

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"gogs.io/gogs/internal/lazyregexp"
)

// Submodule contains information of a Git submodule.
type Submodule struct {
	// The name of the submodule.
	Name string
	// The URL of the submodule.
	URL string
	// The commit ID of the subproject.
	Commit string
}

// loadSubmodules returns submodules found in this commit. Successful results are
// cached. Failed attempts are not cached, allowing retries with a fresh context.
func (c *Commit) loadSubmodules(ctx context.Context) (*sync.Map, error) {
	c.submodulesMu.Lock()
	defer c.submodulesMu.Unlock()

	if c.submodulesSet {
		return c.submodules, nil
	}

	e, err := c.TreeEntry(ctx, ".gitmodules")
	if err != nil {
		return nil, err
	}

	p, err := e.Blob().Bytes(ctx)
	if err != nil {
		return nil, err
	}

	scanner := bufio.NewScanner(bytes.NewReader(p))
	submodules := new(sync.Map)
	var inSection bool
	var path string
	var url string
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "[submodule") {
			inSection = true
			path = ""
			url = ""
			continue
		} else if !inSection {
			continue
		}

		key, value, ok := strings.Cut(scanner.Text(), "=")
		if !ok {
			continue
		}

		switch strings.TrimSpace(key) {
		case "path":
			path = strings.TrimSpace(value)
		case "url":
			url = strings.TrimSpace(value)
		}

		if len(path) > 0 && len(url) > 0 {
			mod := &Submodule{
				Name: path,
				URL:  url,
			}

			mod.Commit, err = c.repo.RevParse(ctx, c.id.String()+":"+mod.Name)
			if err != nil {
				return nil, err
			}

			submodules.Store(path, mod)
			inSection = false
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	c.submodules = submodules
	c.submodulesSet = true
	return c.submodules, nil
}

// Submodule returns submodule by given name. It returns an ErrSubmoduleNotExist
// if the path does not exist as a submodule.
func (c *Commit) Submodule(ctx context.Context, path string) (_ *Submodule, err error) {
	ctx, span := tracer.Start(ctx, "git.Commit.Submodule", trace.WithAttributes(attribute.String("git.commit", c.ID.String())))
	defer func() { endSpan(span, err) }()

	mods, err := c.loadSubmodules(ctx)
	if err != nil {
		return nil, err
	}

	m, has := mods.Load(path)
	if has {
		return m.(*Submodule), nil
	}
	return nil, ErrSubmoduleNotExist
}

var scpSyntax = lazyregexp.New(`^([a-zA-Z0-9_]+@)?([a-zA-Z0-9._-]+):(.*)$`)

// InferSubmoduleURL returns the inferred external URL of the submodule at best effort.
// The `baseURL` should be the URL of the current repository. If the submodule URL looks
// like a relative path, it assumes that the submodule is another repository on the same
// Gogs instance by appending it to the `baseURL` with the commit.
func InferSubmoduleURL(baseURL string, mod *Submodule) string {
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}

	raw := strings.TrimSuffix(mod.URL, "/")
	raw = strings.TrimSuffix(raw, ".git")

	if strings.HasPrefix(raw, "../") {
		return fmt.Sprintf("%s%s/commit/%s", baseURL, raw, mod.Commit)
	}

	parsed, err := url.Parse(raw)
	isSSH := err == nil && parsed.Scheme == "ssh"
	if err != nil {
		// Try parsing as SCP syntax.
		match := scpSyntax.FindAllStringSubmatch(raw, -1)
		if len(match) == 0 {
			return mod.URL
		}
		parsed = &url.URL{
			Scheme: "http",
			Host:   match[0][2],
			Path:   match[0][3],
		}
		isSSH = true
	}

	if isSSH {
		base, err := url.Parse(baseURL)
		if err == nil && (base.Scheme == "http" || base.Scheme == "https") &&
			strings.EqualFold(base.Hostname(), parsed.Hostname()) {
			// A repository URL ends in owner/repository. Preserve any instance
			// prefix and web port rather than using the SSH transport address.
			base.RawQuery = ""
			base.Fragment = ""
			base.User = nil
			return base.JoinPath("..", "..", strings.TrimPrefix(parsed.EscapedPath(), "/"), "commit", mod.Commit).String()
		}
	}

	switch parsed.Scheme {
	case "http", "https":
		raw = parsed.String()
	case "ssh":
		raw = fmt.Sprintf("http://%s%s", parsed.Hostname(), parsed.Path)
	default:
		return raw
	}

	return fmt.Sprintf("%s/commit/%s", raw, mod.Commit)
}
