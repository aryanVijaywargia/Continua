package shim

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// These are ways to give a secret to a command. Continua shows no part of one.
func TestShownArgsHaveNoSecrets(t *testing.T) {
	const secret = "x7Kq2mZpV9tR4wLs8NbYc3Hd"
	tests := [][]string{
		{"server", "--token=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--token", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--token", "123456789"},
		{"server", "--token=123456789"},
		{"server", "-H", "Authorization: Bearer x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "-H", "Authorization: Bearer x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"mcp-remote", "https://x/mcp", "--header", "Authorization: Bearer x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"mcp-remote", "https://x/mcp", "--header", "Authorization:Bearer x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "-H", "Authorization: Basic x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "-H", "Authorization: x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "-H", "Authorization: token x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "-H", "X-API-Key: x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "-H", "Cookie: session=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "-H", "X-Auth: x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "-u", "user:x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"curl", "--user", "user:x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "https://user:x7Kq2mZpV9tR4wLs8NbYc3Hd@host/path"},
		{"server", "https://x7Kq2mZpV9tR4wLs8NbYc3Hd@host/path"},
		{"server", "https://:x7Kq2mZpV9tR4wLs8NbYc3Hd@host/path"},
		{"server", "postgresql://u:x7Kq2mZpV9tR4wLs8NbYc3Hd@h:5432/db"},
		{"server", "postgresql://u:x7Kq2mZp@V9tR4wLs8NbYc3Hd@h:5432/db"},
		{"server", "postgres://h/db?user=u&password=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "redis://:x7Kq2mZpV9tR4wLs8NbYc3Hd@h:6379"},
		{"server", "mongodb+srv://u:x7Kq2mZpV9tR4wLs8NbYc3Hd@h/db"},
		{"mcp-remote", "https://mcp.tavily.com/mcp/?tavilyApiKey=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"mcp-remote", "https://h/mcp?key=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"mcp-remote", "https://h/mcp?sig=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"mcp-remote", "https://h/mcp?auth=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"mcp-remote", "https://actions.zapier.com/mcp/x7Kq2mZpV9tR4wLs8NbYc3Hd/sse"},
		{"env", "GITHUB_TOKEN=x7Kq2mZpV9tR4wLs8NbYc3Hd", "server"},
		{"env", "API_KEY=x7Kq2mZpV9tR4wLs8NbYc3Hd", "server"},
		{"env", "PGPASSWORD=x7Kq2mZpV9tR4wLs8NbYc3Hd", "server"},
		{"env", "OPENAI_KEY=x7Kq2mZpV9tR4wLs8NbYc3Hd", "server"},
		{"env", "DB_PASS=x7Kq2mZpV9tR4wLs8NbYc3Hd", "server"},
		{"env", "MYSQL_PWD=x7Kq2mZpV9tR4wLs8NbYc3Hd", "server"},
		{"docker", "run", "-e", "GITHUB_PERSONAL_ACCESS_TOKEN=x7Kq2mZpV9tR4wLs8NbYc3Hd", "img"},
		{"docker", "run", "--env=API_TOKEN=x7Kq2mZpV9tR4wLs8NbYc3Hd", "img"},
		{"docker", "run", "-eAPI_TOKEN=x7Kq2mZpV9tR4wLs8NbYc3Hd", "img"},
		{"mysql", "-px7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"mysql", "-p", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--pass", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--pwd", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--pat", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--key", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--auth", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--api-key", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--apiKey", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--api.key", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--figma-api-key=x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--client-secret", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--accessToken", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--api-key", "-x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--password", "two words x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--password=two words x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--password='x7Kq2mZpV9tR4wLs8NbYc3Hd b'"},
		{"server", "--password=abc,x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--password=a&x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--password=a;x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", `--password=a"x7Kq2mZpV9tR4wLs8NbYc3Hd`},
		{"server", "--token=a x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "Server=h;User Id=u;Password=x7Kq2mZpV9tR4wLs8NbYc3Hd;"},
		{"server", "Server=h;Pwd=x7Kq2mZpV9tR4wLs8NbYc3Hd;"},
		{"server", "DefaultEndpointsProtocol=https;AccountName=n;AccountKey=x7Kq2mZpV9tR4wLs8NbYc3Hd==;"},
		{"server", "Endpoint=sb://x/;SharedAccessKeyName=n;SharedAccessKey=x7Kq2mZpV9tR4wLs8NbYc3Hd="},
		{"server", "host=h password=x7Kq2mZpV9tR4wLs8NbYc3Hd dbname=d"},
		{"server", "host=h password='x7Kq2mZp V9tR4wLs8NbYc3Hd' dbname=d"},
		{"sh", "-c", "TOKEN=x7Kq2mZpV9tR4wLs8NbYc3Hd exec server --x"},
		{"sh", "-c", "server --token x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"sh", "-c", "server --api-key x7Kq2mZpV9tR4wLs8NbYc3Hd --port 1"},
		{"bash", "-lc", "curl -H 'Authorization: Bearer x7Kq2mZpV9tR4wLs8NbYc3Hd' x"},
		{"env", `OPENAPI_MCP_HEADERS={"Authorization": "Bearer x7Kq2mZpV9tR4wLs8NbYc3Hd", "Notion-Version": "2022-06-28"}`, "server"},
		{"server", `{"headers":{"Authorization":"Bearer x7Kq2mZpV9tR4wLs8NbYc3Hd"}}`},
		{"server", "--config", `{"apiKey":"x7Kq2mZpV9tR4wLs8NbYc3Hd"}`},
		{"server", "glpat-x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "ntn_x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "npm_x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "lin_api_x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "--token\n", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		{"server", "/token", "x7Kq2mZpV9tR4wLs8NbYc3Hd"},
		// Secrets that look like words.
		{"server", "--password", "correct-horse"}, {"server", "--password=correct-horse"}, {"mysql", "-p", "correct-horse"},
		{"curl", "-u", "me:correct-horse"}, {"env", "DB_PASS=correct-horse", "server"}, {"docker", "run", "-eDB_PASS=correct-horse"},
		{"docker", "run", "-e", "X=correct-horse"}, {"server", "postgresql://me:correct-horse@h/db"}, {"server", "https://h/mcp?x=correct-horse"},
		{"server", "https://h/mcp#correct-horse"}, {"server", "--header", "correct-horse"}, {"server", "--user-pat", "correct-horse"},
		{"mysql", "-pcorrect-horse1"}, {"server", "--pin=123456789"}, {"server", "--token", "--", "correct-horse x"},
		{"server", "--db", "admin:correct-horse@localhost"}, {"server", "--db=admin:correct-horse@localhost:5432/app"},
		{"server", "admin:correct-horse@localhost"}, {"server", ":correct-horse@localhost"}, {"server", "jdbc:mysql://me:correct-horse@h/db"},
		{"server", "--connection", "correct-horse"}, {"server", "--connectionString=correct-horse"}, {"server", "--license", "correct-horse"},
		{"server", "--TOKEN", "correct-horse"}, {"server", "--accessKey", "correct-horse"}, {"server", "--oauth2-client-secret", "correct-horse"},
	}
	for _, argv := range tests {
		shown := shownArgs(argv)
		assert.Equal(t, argv[0], shown[0])
		text := strings.Join(shown, "\n")
		for _, part := range []string{secret[:8], secret[len(secret)-8:], "123456789", "correct", "horse"} {
			assert.NotContains(t, text, part, "%q", argv)
		}
		assert.Contains(t, text, Hidden, "%q", argv)
	}
}

// The rest of a command stays readable.
func TestShownArgs(t *testing.T) {
	tests := []struct{ argv, want []string }{
		{
			[]string{"npx", "-y", "@modelcontextprotocol/server-filesystem@2025.11.25", "/Users/me/Projects/app_2"},
			[]string{"npx", "-y", "@modelcontextprotocol/server-filesystem@2025.11.25", "/Users/me/Projects/app_2"},
		},
		{
			[]string{"docker", "run", "-i", "--rm", "-e", "GITHUB_TOKEN", "-v=/a:/b", "ghcr.io/github/github-mcp-server:v1.2.3"},
			[]string{"docker", "run", "-i", "--rm", "-e", "GITHUB_TOKEN", "-v=/a:/b", "ghcr.io/github/github-mcp-server:v1.2.3"},
		},
		{
			[]string{"python3", "-m", "server", "--port", "8080", "--host=127.0.0.1", "--timeout=30s", "--log-level", "debug", "--api-key", "k", "--verbose"},
			[]string{"python3", "-m", "server", "--port", "8080", "--host=127.0.0.1", "--timeout=30s", "--log-level", "debug", "--api-key", "[HIDDEN]", "--verbose"},
		},
		{
			[]string{"server", "--no-auth", "--port", "80", "--token=t0p", "--url", "https://mcp.example.com:8443/v1/mcp", "X=1"},
			[]string{"server", "--no-auth", "--port", "80", "--token=[HIDDEN]", "--url", "https://mcp.example.com:8443/v1/mcp", "X=[HIDDEN]"},
		},
		{
			[]string{"server", "postgresql://me:pw@db.example.com:5432/app?sslmode=require", "https://h/s/x7Kq2mZpV9tR4wLs/mcp", "https://x7Kq2mZpV9tR4wLs.example.com/"},
			[]string{"server", "postgresql://[HIDDEN]@db.example.com:5432/app?[HIDDEN]", "https://h/[HIDDEN]", "https://[HIDDEN]"},
		},
		{
			[]string{"sh", "-c", "server --port 1", "me@example.com", "", "-", "--", "-p8080", "C:\\Tools\\server.exe", "./données"},
			[]string{"sh", "-c", "[HIDDEN]", "[HIDDEN]", "", "-", "--", "-p[HIDDEN]", "C:\\Tools\\server.exe", "./données"},
		},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, shownArgs(tt.argv))
	}
}
