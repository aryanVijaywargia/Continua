package upstreams

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	}
}

// A header names its variables; Resolve reads them when a session opens, and an error never
// has a value.
func TestResolve(t *testing.T) {
	t.Parallel()
	s := Server{Name: "docs", URL: "https://mcp.example.com/mcp", Headers: []string{"Authorization: Bearer ${TOKEN}", "X-Tenant: acme"}}
	require.NoError(t, s.Validate())

	address, header, err := s.Resolve(lookup(map[string]string{"TOKEN": "t-1"}))
	require.NoError(t, err)
	assert.Equal(t, s.URL, address)
	assert.Equal(t, http.Header{"Authorization": {"Bearer t-1"}, "X-Tenant": {"acme"}}, header)

	// Only ${VAR} is a variable: a "$" alone is a part of the value.
	plain := Server{Headers: []string{"X-Price: $5 and $HOME, ${TOKEN}$"}}
	_, header, err = plain.Resolve(lookup(map[string]string{"TOKEN": "t-1"}))
	require.NoError(t, err)
	assert.Equal(t, "$5 and $HOME, t-1$", header.Get("X-Price"))

	_, _, err = s.Resolve(lookup(nil))
	require.EqualError(t, err, "header Authorization: the environment variable TOKEN is not set")
	_, _, err = s.Resolve(lookup(map[string]string{"TOKEN": "a\nb"}))
	require.EqualError(t, err, `header "Authorization": HTTP does not allow this name, or a character of the value`)
}

func TestShownURL(t *testing.T) {
	t.Parallel()
	for address, shown := range map[string]string{
		"https://mcp.example.com":           "https://mcp.example.com",
		"https://mcp.example.com/":          "https://mcp.example.com",
		"https://mcp.example.com/mcp":       "https://mcp.example.com/...",
		"http://127.0.0.1:9000/?key=secret": "http://127.0.0.1:9000/...",
		"https://user:pass@mcp.example.com": "https://mcp.example.com/...",
	} {
		assert.Equal(t, shown, (&Server{URL: address}).ShownURL(), address)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	for _, s := range []Server{
		{Name: "", URL: "https://a.example"},
		{Name: "a/b", URL: "https://a.example"},
		{Name: ".hidden", URL: "https://a.example"},
		{Name: "a", URL: "ftp://a.example"},
		{Name: "a", URL: "https://"},
		{Name: "a", URL: "https://a.example", Headers: []string{"no colon"}},
	} {
		assert.Error(t, s.Validate(), "%+v", s)
	}
}

// The registry keeps the servers by name, in a file that only its owner reads.
func TestRegistry(t *testing.T) {
	t.Parallel()
	r := New(filepath.Join(t.TempDir(), "home", "mcp-servers.json"))
	servers, err := r.List()
	require.NoError(t, err)
	assert.Empty(t, servers)

	require.NoError(t, r.Add(&Server{Name: "b", URL: "https://b.example"}))
	require.NoError(t, r.Add(&Server{Name: "a", URL: "https://a.example"}))
	require.ErrorIs(t, r.Add(&Server{Name: "a", URL: "https://c.example"}), ErrExists)
	servers, err = r.List()
	require.NoError(t, err)
	require.Len(t, servers, 2)
	assert.Equal(t, "a", servers[0].Name)

	s, found, err := r.Get("b")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "https://b.example", s.URL)

	require.NoError(t, r.Remove("b"))
	require.ErrorIs(t, r.Remove("b"), ErrNotFound)
	_, found, err = r.Get("b")
	require.NoError(t, err)
	assert.False(t, found)
}
