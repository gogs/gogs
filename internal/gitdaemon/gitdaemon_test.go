package gitdaemon

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unknwon.dev/x/logx"
)

func TestParseRequest(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    *daemonRequest
		wantErr bool
	}{
		{
			name:    "command and path only",
			payload: []byte("git-upload-pack /alice/example.git\x00"),
			want: &daemonRequest{
				command:  "git-upload-pack",
				repoPath: "/alice/example.git",
			},
		},
		{
			name:    "with host",
			payload: []byte("git-upload-pack /alice/example.git\x00host=example.com:9418\x00"),
			want: &daemonRequest{
				command:  "git-upload-pack",
				repoPath: "/alice/example.git",
				host:     "example.com:9418",
			},
		},
		{
			name:    "with host and protocol version 2",
			payload: []byte("git-upload-pack /alice/example.git\x00host=example.com\x00\x00version=2\x00"),
			want: &daemonRequest{
				command:  "git-upload-pack",
				repoPath: "/alice/example.git",
				host:     "example.com",
				protocol: "version=2",
			},
		},
		{
			name:    "without host and with protocol version 2",
			payload: []byte("git-upload-pack /alice/example.git\x00\x00version=2\x00"),
			want: &daemonRequest{
				command:  "git-upload-pack",
				repoPath: "/alice/example.git",
				protocol: "version=2",
			},
		},
		{
			name:    "unsupported protocol version ignored",
			payload: []byte("git-upload-pack /alice/example.git\x00host=example.com\x00\x00version=99\x00"),
			want: &daemonRequest{
				command:  "git-upload-pack",
				repoPath: "/alice/example.git",
				host:     "example.com",
			},
		},
		{
			name:    "missing NUL terminator",
			payload: []byte("git-upload-pack /alice/example.git"),
			wantErr: true,
		},
		{
			name:    "missing repository path",
			payload: []byte("git-upload-pack\x00"),
			wantErr: true,
		},
		{
			name:    "unterminated host",
			payload: []byte("git-upload-pack /alice/example.git\x00host=example.com"),
			wantErr: true,
		},
		{
			name:    "missing extra NUL before extended attributes",
			payload: []byte("git-upload-pack /alice/example.git\x00host=example.com\x00version=2\x00"),
			wantErr: true,
		},
		{
			name:    "unterminated extended attribute",
			payload: []byte("git-upload-pack /alice/example.git\x00host=example.com\x00\x00version=2"),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseRequest(tc.payload)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseRepositoryPath(t *testing.T) {
	tests := []struct {
		raw       string
		wantOwner string
		wantRepo  string
		wantWiki  bool
		wantOK    bool
	}{
		{raw: "/alice/example.git", wantOwner: "alice", wantRepo: "example", wantOK: true},
		{raw: "alice/example.git", wantOwner: "alice", wantRepo: "example", wantOK: true},
		{raw: "/alice/example", wantOwner: "alice", wantRepo: "example", wantOK: true},
		{raw: "/alice/example.wiki.git", wantOwner: "alice", wantRepo: "example", wantWiki: true, wantOK: true},
		{raw: "/alice/example.wiki", wantOwner: "alice", wantRepo: "example", wantWiki: true, wantOK: true},
		{raw: "", wantOK: false},
		{raw: "/", wantOK: false},
		{raw: "//alice/example.git", wantOK: false},
		{raw: "/alice", wantOK: false},
		{raw: "/alice/sub/example.git", wantOK: false},
		{raw: "/../alice/example.git", wantOK: false},
		{raw: "/alice/../example.git", wantOK: false},
		{raw: "/alice/..git", wantOwner: "alice", wantRepo: ".", wantOK: false},
		{raw: "/alice/...git", wantOwner: "alice", wantRepo: "..", wantOK: false},
		{raw: "/alice/.git", wantOK: false},
		{raw: "/alice/.wiki.git", wantOK: false},
		{raw: `/alice/example\bar.git`, wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			owner, repo, isWiki, ok := parseRepositoryPath(tc.raw)
			assert.Equal(t, tc.wantOK, ok)
			if !tc.wantOK {
				return
			}
			assert.Equal(t, tc.wantOwner, owner)
			assert.Equal(t, tc.wantRepo, repo)
			assert.Equal(t, tc.wantWiki, isWiki)
		})
	}
}

func TestReadWritePktLine(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, writeErrPacket(&buf, "Unsupported service"))

	payload, err := readPktLine(&buf)
	require.NoError(t, err)
	assert.Equal(t, "ERR Unsupported service\n", string(payload))

	t.Run("flush packet rejected as request", func(t *testing.T) {
		_, err := readPktLine(strings.NewReader("0000"))
		assert.Error(t, err)
	})

	t.Run("invalid hex header", func(t *testing.T) {
		_, err := readPktLine(strings.NewReader("zzzz"))
		assert.Error(t, err)
	})
}

func TestHandleConnRejectsInvalidAndReceivePack(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	serveListener(ctx, logx.NewNoopLogger(), listener)

	send := func(t *testing.T, raw string) string {
		t.Helper()
		conn, err := net.Dial("tcp", listener.Addr().String())
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()

		_, err = conn.Write([]byte(raw))
		require.NoError(t, err)
		payload, err := readPktLine(conn)
		require.NoError(t, err)
		return string(payload)
	}

	t.Run("git-receive-pack is rejected", func(t *testing.T) {
		req := "git-receive-pack /alice/example.git\x00host=localhost\x00"
		pkt := fmt.Sprintf("%04x%s", len(req)+4, req)
		assert.Equal(t, "ERR Unsupported service\n", send(t, pkt))
	})

	t.Run("malformed packet is rejected", func(t *testing.T) {
		req := "git-upload-pack /alice/example.git"
		pkt := fmt.Sprintf("%04x%s", len(req)+4, req)
		assert.Equal(t, "ERR Invalid request\n", send(t, pkt))
	})
}
