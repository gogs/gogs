package gitdaemon

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/errors"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/database"
	"gogs.io/gogs/internal/git"
	"gogs.io/gogs/internal/repox"
	"gogs.io/gogs/internal/telemetry"
)

var tracer = otel.Tracer("gogs.io/gogs/internal/gitdaemon")

var connections atomic.Int64

// Connections returns how many clients are connected to the builtin Git
// protocol server.
func Connections() int64 {
	return connections.Load()
}

const (
	// maxConnections bounds the number of concurrent Git protocol sessions.
	maxConnections = 128
	// requestTimeout bounds how long a client may take to send the initial
	// pkt-line request before the connection is closed.
	requestTimeout = 15 * time.Second
	// maxPacketPayload is the maximum payload length of a Git pkt-line (65520 - 4).
	maxPacketPayload = 65516
	// accessDeniedMessage is returned for missing, private, or inaccessible
	// repositories so callers cannot enumerate private repositories.
	accessDeniedMessage = "Repository does not exist or you do not have access"
)

// allowedServices maps the read-only Git protocol commands to their service.
// The unauthenticated git:// protocol never accepts pushes (git-receive-pack).
var allowedServices = map[string]git.Service{
	"git-upload-pack":    git.ServiceUploadPack,
	"git-upload-archive": git.ServiceUploadArchive,
}

type daemonRequest struct {
	command  string
	repoPath string
	host     string
	protocol string
}

// Listen starts a read-only Git protocol (git://) server listening on the
// configured host and port, and stops accepting connections when ctx is done.
func Listen(ctx context.Context, logger *logx.Logger, opts conf.GitServerOpts) error {
	addr := net.JoinHostPort(opts.ListenHost, strconv.Itoa(opts.ListenPort))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.Wrapf(err, "listen on %s", addr)
	}
	serveListener(ctx, logger, listener)
	return nil
}

func serveListener(ctx context.Context, logger *logx.Logger, listener net.Listener) {
	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()

	sem := make(chan struct{}, maxConnections)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
					return
				}
				logger.Error("Failed to accept incoming Git protocol connection", "error", err)
				continue
			}

			select {
			case sem <- struct{}{}:
			default:
				_ = writeErrPacket(conn, "Server is busy")
				_ = conn.Close()
				continue
			}

			connections.Add(1)
			go func() {
				defer func() {
					connections.Add(-1)
					<-sem
					_ = conn.Close()
				}()
				handleConn(ctx, logger, conn)
			}()
		}
	}()
}

func handleConn(parentCtx context.Context, logger *logx.Logger, conn net.Conn) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("Panic while serving Git protocol connection", "remoteAddr", conn.RemoteAddr(), "panic", r, "stack", string(debug.Stack()))
		}
	}()

	if err := conn.SetReadDeadline(time.Now().Add(requestTimeout)); err != nil {
		logger.Error("Failed to set read deadline", "remoteAddr", conn.RemoteAddr(), "error", err)
		return
	}
	payload, err := readPktLine(conn)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			logger.Debug("Failed to read Git protocol request", "remoteAddr", conn.RemoteAddr(), "error", err)
			_ = writeErrPacket(conn, "Invalid request")
		}
		return
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		logger.Error("Failed to clear read deadline", "remoteAddr", conn.RemoteAddr(), "error", err)
		return
	}

	req, err := parseRequest(payload)
	if err != nil {
		logger.Debug("Rejected malformed Git protocol request", "remoteAddr", conn.RemoteAddr(), "error", err)
		_ = writeErrPacket(conn, "Invalid request")
		return
	}

	ctx, span := tracer.Start(parentCtx, spanName(req.command))
	if req.protocol != "" {
		span.SetAttributes(attribute.String("git.protocol", req.protocol))
	}
	defer span.End()

	if err := serveRequest(ctx, req, conn); err != nil {
		span.SetStatus(codes.Error, err.Error())
		var clientErr *requestError
		if errors.As(err, &clientErr) {
			_ = writeErrPacket(conn, clientErr.userMessage)
			if clientErr.err != nil {
				logger.Error("Failed to serve Git protocol request", "command", req.command, "path", req.repoPath, "error", clientErr.err)
			}
			return
		}
		logger.Error("Failed to serve Git protocol request", "command", req.command, "path", req.repoPath, "error", err)
		_ = writeErrPacket(conn, "Internal error")
	}
}

func spanName(command string) string {
	if _, ok := allowedServices[command]; ok {
		return "git " + command
	}
	return "git"
}

type requestError struct {
	userMessage string
	err         error
}

func (e *requestError) Error() string {
	if e.err == nil {
		return e.userMessage
	}
	return e.userMessage + ": " + e.err.Error()
}

func serveRequest(ctx context.Context, req *daemonRequest, rw io.ReadWriter) error {
	service, ok := allowedServices[req.command]
	if !ok {
		return &requestError{userMessage: "Unsupported service"}
	}

	if conf.Auth.RequireSigninView {
		return &requestError{userMessage: accessDeniedMessage}
	}

	ownerName, repoName, isWiki, ok := parseRepositoryPath(req.repoPath)
	if !ok {
		return &requestError{userMessage: accessDeniedMessage}
	}

	owner, err := database.Handle.Users().GetByUsername(ctx, ownerName)
	if err != nil {
		if database.IsErrUserNotExist(err) {
			return &requestError{userMessage: accessDeniedMessage}
		}
		return &requestError{userMessage: "Internal error", err: errors.Wrap(err, "get owner")}
	}

	repo, err := database.Handle.Repositories().GetByName(ctx, owner.ID, repoName)
	if err != nil {
		if database.IsErrRepoNotExist(err) {
			return &requestError{userMessage: accessDeniedMessage}
		}
		return &requestError{userMessage: "Internal error", err: errors.Wrap(err, "get repository")}
	}
	telemetry.SetRepository(ctx, repo.ID)

	if isWiki {
		if !repo.EnableWiki || repo.EnableExternalWiki || (repo.IsPrivate && !repo.AllowPublicWiki) {
			return &requestError{userMessage: accessDeniedMessage}
		}
	} else if repo.IsPrivate {
		return &requestError{userMessage: accessDeniedMessage}
	}

	targetName := repo.Name
	if isWiki {
		targetName += ".wiki"
	}
	diskPath := repox.RepositoryPath(owner.Name, targetName)
	rootPrefix := filepath.Clean(conf.Repository.Root) + string(filepath.Separator)
	if !strings.HasPrefix(filepath.Clean(diskPath), rootPrefix) {
		return &requestError{userMessage: accessDeniedMessage}
	}
	info, err := os.Stat(diskPath)
	if err != nil || !info.IsDir() {
		return &requestError{userMessage: accessDeniedMessage}
	}

	if err := git.RunService(ctx, service, diskPath, git.ServiceOptions{
		Stdin:    rw,
		Stdout:   rw,
		Protocol: req.protocol,
	}); err != nil {
		return &requestError{userMessage: "Internal error", err: err}
	}
	return nil
}

// readPktLine reads a single Git pkt-line payload (excluding the 4-byte hex
// length header). Special packets (0000..0003) return an empty payload error.
func readPktLine(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	var rawLen [2]byte
	if _, err := hex.Decode(rawLen[:], hdr[:]); err != nil {
		return nil, errors.Wrap(err, "decode packet length")
	}
	pktLen := int(rawLen[0])<<8 | int(rawLen[1])
	if pktLen < 4 || pktLen-4 > maxPacketPayload {
		return nil, errors.Newf("invalid packet length %d", pktLen)
	}
	payload := make([]byte, pktLen-4)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// writeErrPacket writes a Git pkt-line ERR packet ("ERR <msg>\n").
func writeErrPacket(w io.Writer, msg string) error {
	line := "ERR " + msg + "\n"
	_, err := fmt.Fprintf(w, "%04x%s", len(line)+4, line)
	return err
}

// parseRequest parses a Git daemon request payload of the form:
// "<command> <pathname>\0[host=<host>\0][\0version=<n>\0...]".
//
// Docs: https://git-scm.com/docs/pack-protocol#_git_transport
func parseRequest(payload []byte) (*daemonRequest, error) {
	nul := bytes.IndexByte(payload, 0)
	if nul <= 0 {
		return nil, errors.New("missing NUL after request command and path")
	}
	first := string(payload[:nul])
	command, repoPath, ok := strings.Cut(first, " ")
	if !ok || command == "" || repoPath == "" {
		return nil, errors.New("missing command or repository path")
	}

	req := &daemonRequest{
		command:  command,
		repoPath: repoPath,
	}

	rest := payload[nul+1:]
	if len(rest) == 0 {
		return req, nil
	}

	// Optional virtual-host parameter immediately follows the first NUL,
	// terminated by a NUL. Extended parameters (such as version=2) follow an
	// additional empty NUL field.
	nextNul := bytes.IndexByte(rest, 0)
	if nextNul == -1 {
		return nil, errors.New("unterminated host parameter")
	}
	if nextNul > 0 {
		param := string(rest[:nextNul])
		if host, ok := strings.CutPrefix(param, "host="); ok {
			req.host = host
		}
		rest = rest[nextNul+1:]
		if len(rest) > 0 {
			if rest[0] != 0 {
				return nil, errors.New("missing NUL separator before extended attributes")
			}
			rest = rest[1:]
		}
	} else {
		// Empty host slot ("\0\0version=2\0"): consume the extra NUL.
		rest = rest[1:]
	}

	for len(rest) > 0 {
		end := bytes.IndexByte(rest, 0)
		if end == -1 {
			return nil, errors.New("unterminated extended attribute")
		}
		attr := string(rest[:end])
		rest = rest[end+1:]
		if attr == "" {
			continue
		}
		if git.IsSupportedProtocol(attr) {
			req.protocol = attr
		}
	}
	return req, nil
}

// parseRepositoryPath parses "/owner/repo[.wiki][.git]" into owner, repository
// name, and whether the wiki repository was requested. It rejects paths with
// extra segments, traversal elements, backslashes, or empty names.
func parseRepositoryPath(rawPath string) (owner, repo string, isWiki, ok bool) {
	if strings.ContainsRune(rawPath, '\\') || strings.ContainsRune(rawPath, 0) {
		return "", "", false, false
	}
	trimmed := strings.TrimPrefix(rawPath, "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") {
		return "", "", false, false
	}
	owner, rest, found := strings.Cut(trimmed, "/")
	if !found || strings.ContainsRune(rest, '/') {
		return "", "", false, false
	}
	if !isSafeSegment(owner) || !isSafeSegment(rest) {
		return "", "", false, false
	}
	name := strings.TrimSuffix(rest, ".git")
	name, isWiki = strings.CutSuffix(name, ".wiki")
	if !isSafeSegment(name) {
		return "", "", false, false
	}
	return owner, name, isWiki, true
}

func isSafeSegment(s string) bool {
	return s != "" && s != "." && s != ".."
}
