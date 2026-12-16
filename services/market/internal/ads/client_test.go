package ads

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScrubErrorRemovesURLAndCredentials(t *testing.T) {
	c := &Client{user: "igor18076@gmail.com", token: "secret-token-123"}
	msg := `Get "https://ads-api.ru/main/api?category_id=2&user=igor18076%40gmail.com&token=secret-token-123&withphone=0": dial tcp: i/o timeout`
	out := c.scrubError(msg)
	require.NotContains(t, out, "secret-token-123")
	require.NotContains(t, out, "igor18076")
	require.NotContains(t, out, "gmail")
	require.NotContains(t, out, "https://")
	require.NotContains(t, out, "ads-api.ru")
	require.Contains(t, out, "[url]")
	require.LessOrEqual(t, len(out), 500)
}

func TestScrubErrorKeepsSafeText(t *testing.T) {
	c := &Client{user: "u@example.test", token: "tok"}
	out := c.scrubError("ads api: http=401 code=401: Неверный user или token")
	require.Contains(t, out, "401")
	require.Contains(t, out, "Неверный")
	require.False(t, strings.Contains(out, "https://"))
}

func TestURLPattern(t *testing.T) {
	in := `x Get "http://127.0.0.1:1/a?b=c" y https://ads-api.ru/main/api?x=1`
	out := urlPattern.ReplaceAllString(in, "[url]")
	require.NotContains(t, out, "http://")
	require.NotContains(t, out, "https://")
	require.Equal(t, `x Get "[url]" y [url]`, out)
}
