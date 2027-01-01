package git

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/cockroachdb/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Repository contains information of a Git repository.
type Repository struct {
	path string

	cachedCommits sync.Map
	cachedTags    sync.Map
	cachedTrees   sync.Map
}

// Path returns the path of the repository.
func (r *Repository) Path() string {
	return r.path
}

const logFormatHashOnly = `format:%H`

// parsePrettyFormatLogToList returns a list of commits parsed from given logs
// that are formatted in logFormatHashOnly.
func (r *Repository) parsePrettyFormatLogToList(ctx context.Context, logs []byte) ([]*Commit, error) {
	if len(logs) == 0 {
		return []*Commit{}, nil
	}

	// One "git cat-file --batch" reads all the commits, which is much faster
	// than a process for each of them in long lists.
	stdout, err := execInput(ctx, r.path, []string{"cat-file", "--batch"}, nil, bytes.NewReader(append(logs, '\n')))
	if err != nil {
		return nil, err
	}

	ids := bytes.Split(logs, []byte{'\n'})
	commits := make([]*Commit, len(ids))
	for i, id := range ids {
		// Each object is "<id> <type> <size>\n<content>\n", and a missing one is
		// "<id> missing\n".
		header, rest, _ := bytes.Cut(stdout, []byte{'\n'})
		fields := strings.Fields(string(header))
		if len(fields) != 3 || fields[1] != "commit" {
			return nil, ErrRevisionNotExist
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size >= len(rest) {
			return nil, errors.Newf("malformed cat-file output for %q", header)
		}

		commits[i], err = parseCommit(rest[:size])
		if err != nil {
			return nil, err
		}
		commits[i].repo = r
		commits[i].ID = MustIDFromString(string(id))
		r.cachedCommits.Store(commits[i].ID.String(), commits[i])
		stdout = rest[size+1:]
	}
	return commits, nil
}

// InitOptions contains optional arguments for initializing a repository.
//
// Docs: https://git-scm.com/docs/git-init
type InitOptions struct {
	// Indicates whether the repository should be initialized in bare format.
	Bare bool
	// The hash algorithm of the repository, or empty to use the default.
	ObjectFormat ObjectFormat
}

// Init initializes a new Git repository.
func Init(ctx context.Context, path string, opts ...InitOptions) (err error) {
	ctx, span := tracer.Start(ctx, "git.Init", trace.WithAttributes(attribute.String("git.dir", path)))
	defer func() { endSpan(span, err) }()

	var opt InitOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	err = os.MkdirAll(path, os.ModePerm)
	if err != nil {
		return err
	}

	args := []string{"init"}
	if opt.Bare {
		args = append(args, "--bare")
	}
	if opt.ObjectFormat != "" {
		args = append(args, "--object-format="+string(opt.ObjectFormat))
	}
	args = append(args, "--end-of-options")
	_, err = exec(ctx, path, args, nil)
	return err
}

// Open opens the repository at the given path. It returns an os.ErrNotExist if
// the path does not exist.
func Open(repoPath string) (*Repository, error) {
	repoPath, err := filepath.Abs(repoPath)
	if err != nil {
		return nil, err
	} else if !isDir(repoPath) {
		return nil, os.ErrNotExist
	}

	return &Repository{path: repoPath}, nil
}

// CloneOptions contains optional arguments for cloning a repository.
//
// Docs: https://git-scm.com/docs/git-clone
type CloneOptions struct {
	// Indicates whether the repository should be cloned as a mirror.
	Mirror bool
	// Indicates whether the repository should be cloned in bare format.
	Bare bool
	// Indicates whether to suppress the log output.
	Quiet bool
	// Indicates whether to skip verifying the TLS certificate of an HTTPS remote.
	SkipTLSVerify bool
	// The additional environment variables to run the command with.
	Envs []string
}

// Clone clones the repository from remote URL to the destination.
func Clone(ctx context.Context, url, dst string, opts ...CloneOptions) (err error) {
	ctx, span := tracer.Start(ctx, "git.Clone", trace.WithAttributes(attribute.String("git.url", redactURL(url)), attribute.String("git.dir", dst)))
	defer func() { endSpan(span, err) }()

	var opt CloneOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	err = os.MkdirAll(path.Dir(dst), os.ModePerm)
	if err != nil {
		return err
	}

	args := []string{"clone"}
	if opt.Mirror {
		args = append(args, "--mirror")
	}
	if opt.Bare {
		args = append(args, "--bare")
	}
	if opt.Quiet {
		args = append(args, "--quiet")
	}
	if opt.SkipTLSVerify {
		args = append(args, "--config", "http.sslVerify=false")
	}

	args = append(args, "--end-of-options", url, dst)
	_, err = exec(ctx, "", args, opt.Envs)
	return err
}

// PushOptions contains optional arguments for pushing repository changes.
//
// Docs: https://git-scm.com/docs/git-push
type PushOptions struct {
	// The additional environment variables to run the command with.
	Envs []string
	// When set, the push is rejected unless the remote reference has this ID, or
	// does not exist when it is the empty ID.
	ExpectedOldID string
}

// ErrReferenceConflict is returned when a push with an expected old ID finds
// the remote reference elsewhere, or cannot create it next to another
// reference, e.g., "refs/heads/a" next to "refs/heads/a/b".
var ErrReferenceConflict = errors.New("reference conflict")

// pushConflictReasons are the reasons "git push --porcelain" gives for
// rejecting a reference that ErrReferenceConflict covers.
var pushConflictReasons = []string{
	"(stale info)",
	"(reference already exists)",
	"(refname conflict)",
	"(incorrect old value provided)",
}

// Push pushes local changes to given remote and branch for the repository.
func (r *Repository) Push(ctx context.Context, remote, branch string, opts ...PushOptions) (err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.Push", trace.WithAttributes(attribute.String("git.dir", r.path), attribute.String("git.remote", remote), attribute.String("git.branch", branch)))
	defer func() { endSpan(span, err) }()

	var opt PushOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	if opt.ExpectedOldID == "" {
		_, err = exec(ctx, r.path, []string{"push", "--end-of-options", remote, branch}, opt.Envs)
		return err
	}

	_, dst, _ := strings.Cut(branch, ":")
	expected := opt.ExpectedOldID
	if IsEmptyID(expected) {
		expected = ""
	}
	args := []string{"push", "--porcelain", "--force-with-lease=" + dst + ":" + expected, "--end-of-options", remote, branch}
	stdout := new(bytes.Buffer)
	_, err = run(ctx, r.path, args, opt.Envs, nil, stdout)
	// Each reference gets a line of a flag, the refspec and a summary, e.g.,
	// "!\t<src>:<dst>\t[rejected] (stale info)". A reference already at the new ID
	// is "up to date" with the flag "=", and Git exits with 0 although the
	// expected old ID differs.
	for line := range strings.Lines(stdout.String()) {
		fields := strings.SplitN(strings.TrimSpace(line), "\t", 3)
		if len(fields) < 3 || !strings.HasSuffix(fields[1], ":"+dst) {
			continue
		}
		if fields[0] == "=" {
			return ErrReferenceConflict
		}
		for _, reason := range pushConflictReasons {
			if strings.HasSuffix(fields[2], reason) {
				return ErrReferenceConflict
			}
		}
	}
	return err
}

// ApplyCheckOptions contains optional arguments for checking a patch.
//
// Docs: https://git-scm.com/docs/git-apply
type ApplyCheckOptions struct {
	// Indicates whether to ignore whitespace differences in context lines.
	IgnoreWhitespace bool
}

// ApplyCheck returns an error if the patch file in given path does not apply
// cleanly to the index of the repository.
func (r *Repository) ApplyCheck(ctx context.Context, patchPath string, opts ...ApplyCheckOptions) (err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.ApplyCheck", trace.WithAttributes(attribute.String("git.dir", r.path)))
	defer func() { endSpan(span, err) }()

	var opt ApplyCheckOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	args := []string{"apply", "--check", "--cached"}
	if opt.IgnoreWhitespace {
		args = append(args, "--ignore-whitespace")
	}
	args = append(args, "--end-of-options", patchPath)
	_, err = exec(ctx, r.path, args, nil)
	return err
}

// NameStatus contains name status of a commit.
type NameStatus struct {
	Added    []string
	Removed  []string
	Modified []string
}

// ShowNameStatus returns name status of given revision of the repository.
func (r *Repository) ShowNameStatus(ctx context.Context, rev string) (_ *NameStatus, err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.ShowNameStatus", trace.WithAttributes(attribute.String("git.dir", r.path), attribute.String("git.revision", rev)))
	defer func() { endSpan(span, err) }()

	fileStatus := &NameStatus{}
	stdout, w := io.Pipe()
	done := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 2 {
				continue
			}

			switch fields[0][0] {
			case 'A':
				fileStatus.Added = append(fileStatus.Added, fields[1])
			case 'D':
				fileStatus.Removed = append(fileStatus.Removed, fields[1])
			case 'M':
				fileStatus.Modified = append(fileStatus.Modified, fields[1])
			}
		}
		done <- struct{}{}
	}()

	args := []string{"show", "--name-status", "--pretty=format:''", "--end-of-options", rev}

	err = pipe(ctx, r.path, args, w)
	_ = w.Close() // Close writer to exit parsing goroutine.
	if err != nil {
		return nil, err
	}

	<-done
	return fileStatus, nil
}

// RepoShowNameStatus is like Repository.ShowNameStatus for the repository in given path.
func RepoShowNameStatus(ctx context.Context, repoPath, rev string) (*NameStatus, error) {
	r, err := Open(repoPath)
	if err != nil {
		return nil, err
	}
	return r.ShowNameStatus(ctx, rev)
}

// RevParse returns the full length ID, i.e., 40 characters for SHA-1 or 64 for
// SHA-256, by given revision in the repository.
func (r *Repository) RevParse(ctx context.Context, rev string) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.RevParse", trace.WithAttributes(attribute.String("git.dir", r.path), attribute.String("git.revision", rev)))
	defer func() { endSpan(span, err) }()

	// A revision that starts with a dash is never a valid object and would
	// instead be interpreted by "git rev-parse" as a command-line option,
	// allowing argument injection. The "--end-of-options" separator does not
	// help here because "git rev-parse" does not honor it for revisions, so
	// reject such input outright.
	if strings.HasPrefix(rev, "-") {
		return "", ErrRevisionNotExist
	}

	args := []string{"rev-parse", rev}

	commitID, err := exec(ctx, r.path, args, nil)
	if err != nil {
		if isExitStatus(err, 128) {
			return "", ErrRevisionNotExist
		}
		return "", err
	}
	// A range, e.g., "a..b", parses into more than one object.
	id := strings.TrimSpace(string(commitID))
	if strings.Contains(id, "\n") {
		return "", ErrRevisionNotExist
	}
	return id, nil
}

// CountObject contains disk usage report of a repository.
type CountObject struct {
	Count         int64
	Size          int64
	InPack        int64
	Packs         int64
	SizePack      int64
	PrunePackable int64
	Garbage       int64
	SizeGarbage   int64
}

// CountObjects returns disk usage report of the repository.
func (r *Repository) CountObjects(ctx context.Context) (_ *CountObject, err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.CountObjects", trace.WithAttributes(attribute.String("git.dir", r.path)))
	defer func() { endSpan(span, err) }()

	args := []string{"count-objects", "-v", "--end-of-options"}

	stdout, err := exec(ctx, r.path, args, nil)
	if err != nil {
		return nil, err
	}

	toInt64 := func(b []byte) int64 {
		i, _ := strconv.ParseInt(string(b), 10, 64)
		return i
	}

	countObject := new(CountObject)
	for line := range bytes.SplitSeq(stdout, []byte("\n")) {
		switch {
		case bytes.HasPrefix(line, []byte("count: ")):
			countObject.Count = toInt64(line[7:])
		case bytes.HasPrefix(line, []byte("size: ")):
			countObject.Size = toInt64(line[6:]) * 1024
		case bytes.HasPrefix(line, []byte("in-pack: ")):
			countObject.InPack = toInt64(line[9:])
		case bytes.HasPrefix(line, []byte("packs: ")):
			countObject.Packs = toInt64(line[7:])
		case bytes.HasPrefix(line, []byte("size-pack: ")):
			countObject.SizePack = toInt64(line[11:]) * 1024
		case bytes.HasPrefix(line, []byte("prune-packable: ")):
			countObject.PrunePackable = toInt64(line[16:])
		case bytes.HasPrefix(line, []byte("garbage: ")):
			countObject.Garbage = toInt64(line[9:])
		case bytes.HasPrefix(line, []byte("size-garbage: ")):
			countObject.SizeGarbage = toInt64(line[14:]) * 1024
		}
	}

	return countObject, nil
}

// RepoCountObjects is like Repository.CountObjects for the repository in given path.
func RepoCountObjects(ctx context.Context, repoPath string) (*CountObject, error) {
	r, err := Open(repoPath)
	if err != nil {
		return nil, err
	}
	return r.CountObjects(ctx)
}

// FsckOptions contains optional arguments for verifying the objects.
//
// Docs: https://git-scm.com/docs/git-fsck
type FsckOptions struct {
	// Additional arguments to be passed to "git fsck", e.g., "--strict".
	Args []string
}

// Fsck verifies the connectivity and validity of the objects in the database
// for the repository.
func (r *Repository) Fsck(ctx context.Context, opts ...FsckOptions) (err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.Fsck", trace.WithAttributes(attribute.String("git.dir", r.path)))
	defer func() { endSpan(span, err) }()

	var opt FsckOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	args := []string{"fsck"}
	args = append(args, opt.Args...)
	args = append(args, "--end-of-options")
	_, err = exec(ctx, r.path, args, nil)
	return err
}

// RepoFsck is like Repository.Fsck for the repository in given path.
func RepoFsck(ctx context.Context, repoPath string, opts ...FsckOptions) error {
	r, err := Open(repoPath)
	if err != nil {
		return err
	}
	return r.Fsck(ctx, opts...)
}

// GCOptions contains optional arguments for cleaning up the repository.
//
// Docs: https://git-scm.com/docs/git-gc
type GCOptions struct {
	// Additional arguments to be passed to "git gc", e.g., "--aggressive".
	Args []string
}

// GC cleans up unnecessary files and optimizes the repository.
func (r *Repository) GC(ctx context.Context, opts ...GCOptions) (err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.GC", trace.WithAttributes(attribute.String("git.dir", r.path)))
	defer func() { endSpan(span, err) }()

	var opt GCOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	args := []string{"gc"}
	args = append(args, opt.Args...)
	args = append(args, "--end-of-options")
	_, err = exec(ctx, r.path, args, nil)
	return err
}

// RepoGC is like Repository.GC for the repository in given path.
func RepoGC(ctx context.Context, repoPath string, opts ...GCOptions) error {
	r, err := Open(repoPath)
	if err != nil {
		return err
	}
	return r.GC(ctx, opts...)
}

// ConfigGet returns the value of given key in the local Git configuration of
// the repository, or an empty string when the key is not set.
//
// Docs: https://git-scm.com/docs/git-config
func (r *Repository) ConfigGet(ctx context.Context, key string) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.ConfigGet", trace.WithAttributes(attribute.String("git.dir", r.path), attribute.String("git.config.key", key)))
	defer func() { endSpan(span, err) }()

	stdout, err := exec(ctx, r.path, []string{"config", "--local", "--get", "--end-of-options", key}, nil)
	if err != nil {
		if isExitStatus(err, 1) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(stdout)), nil
}

// ConfigSet sets given key to the value in the local Git configuration of the
// repository.
func (r *Repository) ConfigSet(ctx context.Context, key, value string) (err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.ConfigSet", trace.WithAttributes(attribute.String("git.dir", r.path), attribute.String("git.config.key", key)))
	defer func() { endSpan(span, err) }()

	_, err = exec(ctx, r.path, []string{"config", "--local", "--end-of-options", key, value}, nil)
	return err
}

// ConfigUnset removes given key from the local Git configuration of the
// repository. Unsetting a key that is not set is a no-op.
func (r *Repository) ConfigUnset(ctx context.Context, key string) (err error) {
	ctx, span := tracer.Start(ctx, "git.Repository.ConfigUnset", trace.WithAttributes(attribute.String("git.dir", r.path), attribute.String("git.config.key", key)))
	defer func() { endSpan(span, err) }()

	_, err = exec(ctx, r.path, []string{"config", "--local", "--unset-all", "--end-of-options", key}, nil)
	if err != nil && isExitStatus(err, 5) {
		return nil
	}
	return err
}
