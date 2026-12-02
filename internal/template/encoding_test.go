package template

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/conf"
)

func TestToUTF8WithConfiguredCharset(t *testing.T) {
	old := conf.Repository.ANSICharset
	t.Cleanup(func() { conf.Repository.ANSICharset = old })
	conf.Repository.ANSICharset = "Shift_JIS"
	logger := logx.NewNoopLogger()

	// Half-width ﾆｬ is C6 AC in Shift_JIS, also a legal two-byte UTF-8
	// sequence. A final half-width ﾝ (DD) makes the full file invalid UTF-8.
	encoded := append(bytes.Repeat([]byte{0xc6, 0xac, ' '}, 11), 0xc6, 0xac, 0xdd)
	expected := strings.Repeat("ﾆｬ ", 11) + "ﾆｬﾝ"
	got, err := ToUTF8WithErr(logger, encoded)
	require.NoError(t, err)
	require.Equal(t, expected, got)

	got, err = ToUTF8WithErr(logger, []byte("España, 日本"))
	require.NoError(t, err)
	require.Equal(t, "España, 日本", got)
}
