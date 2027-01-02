package redact_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/ai/redact/redacttest"
)

// The texts that come back unchanged.
var negatives = []struct {
	name string
	in   string
}{
	{"output bound in JSON", `{"max_tokens": 1024, "temperature": 0.2}`},
	{"output bound in a flag", "--max_tokens=4096"},
	{"token count", `{"token_count": 42, "input_tokens": 1200}`},
	{"boolean setting", "use_token=true"},
	{"the word bearer", "the bearer of bad news brought instruments"},
	{"the word basic", "a basic understanding of tokenization"},
	{"sk- inside a word", "risk-assessment-framework-version-two and task-scheduler-configuration"},
	{"short sk- word", "sk-learn"},
	{"nanosecond timestamp", "start 1734220800123456789 end"},
	{"card number that fails Luhn", "4111 1111 1111 1112"},
	{"16-digit id that starts with 1", "1234567812345670"},
	{"UUID", "550e8400-e29b-41d4-a716-446655440000"},
	{"trace id", "4bf92f3577b34da6a3ce929d0e0e4736"},
	{"date and time", "2026-12-15T10:30:00Z"},
	{"LAN address", "http://192.168.1.20:11434/v1"},
	{"URL without a password", "https://api.example.com:8443/v1/traces?limit=50"},
	{"version", "anthropic-sdk-go v1.84.0"},
	{"AKIA alone", "AKIA"},
	{"host without a domain", "ann@localhost"},
	{"placeholder", "[SECRET_1] [EMAIL_2]"},
	{"output bound with a colon", "max_tokens: 4096"},
	{"JSON with escapes", `{"msg":"line one\nline two \u00e9","n":1.50}`},
	{"authorization scheme alone", "Authorization: Bearer"},
	{"type of a token", "token: string"},
	{"Python annotation", "def login(password: str = None)"},
	{"fetch credentials", "credentials: include"},
	{"git remote", "git clone git@github.com:acme/repo.git"},
	{"log probabilities", `{"content":[{"token":"Hello","logprob":-0.1,"top_logprobs":[{"token":" world","logprob":-1}]}]}`},
	{"error of a parser", "invalid token: expected ident"},
	{"token from a call", "const token = getToken()"},
	{"token from a request", "token=req.headers.token"},
	{"key from the environment", "api_key = os.getenv('API_KEY')"},
	{"key from a struct", "client.New(Options{APIKey: cfg.APIKey, Password: password})"},
	{"password in Go", "password := os.Getenv(name); if password == nil {"},
	{"password of a shell", `psql "password=$DB_PASSWORD" --token=${TOKEN} --secret=<your-secret>`},
	{"parameters", "function login(apiKey: string): Session {"},
	{"YAML map under a key", "credentials:\n  user: ann\nsecrets:\n  - name: db"},
	{"tokenizer", "tokenizer: cl100k_base"},
	{"tokenizer of an index", "CREATE VIRTUAL TABLE t USING fts5(x, tokenize=unicode61)"},
	{"tokenizer in JSON", `{"tokenizer":"cl100k_base","tokenizerVersion":"v2-2024"}`},
	{"token of the next page", `{"next_page_token":"CAUQAA19x","nextToken":"eyJ2IjoxfQ"}`},
	{"token details", "prompt_tokens_details: {cached: 1}"},
	{"tokens of a model", "tokens: [PAD] [CLS]"},
	{"secretary", "secretary: Ann"},
	{"signature of a function", "signature: def f(x)"},
	{"words with sig", "design: flat, signal: SIGTERM, assign=1"},
	{"Authorization in a sentence", "invalid authorization header"},
	{"working directory", "PWD=/home/ann OLDPWD=/tmp"},
	{"result of a Go test", "--- PASS: TestRedact2Corpus (0.00s)"},
	{"schema of a password", `{"password":{"type":"string","description":"The password of the user","minLength":12}}`},
	{"package version", "react@18.2.0.tgz"},
	{"image size", "logo@2x.png"},
	{"too long for an IP address", "192.168.100.2000"},
	{"three counts", "call 100 200 3000"},
	{"decimal fraction and counts", "0.123 456 7890"},
	{"sum", "x+1000000000"},
	{"name with sk-", "sk-learn-is-a-python-library-name"},
	{"numeric ids", `{"order_id":4532015112830366,"spanId":"4532015112830366","ids":[4532015112830366]}`},
	{"numeric ids in text", "order_id=4532015112830366 \"span_id\": \"4532015112830366\""},
	{"required fields", `{"required":["password","email"],"enum":["api_key","oauth2","token"]}`},
	{"names of two keys", `["access_token","refresh_token"]`},
	{"flags in a sentence", "Error: --password is required. Use --token or --api-key to sign in, --password-file /run/pw to read it"},
	{"flags with variables", `run --password "$PASSWORD" --token $TOKEN --secret-name prod-db --api-key <your-key>`},
	{"help of a command", "  --password string   password of the user"},
	{"help of psql", "  -W, --password           force password prompt\n  -w, --no-password        never prompt for password"},
	{"names of the values of flags", "app --api-key KEY --password TEXT --token (optional) --secret [VALUE]"},
	{"flag in a sentence", "Pass --password when you run it, see --password options"},
	{"flags in Python", `p.add_argument("--password", required=True, help="x"); @click.option("--api-key", prompt=True)`},
	{"flags in Go", `exec.Command("app", "--password", pw), {name: "secret", value: applicationSecret}`},
	{"flags for the place of a secret", "gpg --passphrase-fd 0; docker build --secret id=npmrc,src=.npmrc; ssh --private-key ~/.ssh/id_rsa"},
	{"required fields, two", `{"required":["password","passwordConfirmation"],"enum":["api_key","oauth2"],"columns":["access_token","s3_bucket"]}`},
	{"required fields in text", `schema {"required":["password","password2"]}, columns ["access_token","s3_bucket"]`},
	{"flag before a number in JSON", `["--password",3,"build"]`},
	{"file of a password", "- name: DB_PASSWORD_FILE\n  value: /run/secrets/db\n- name: DB_PASSWORD\n  value: \"$(PW)\""},
	{"flags in sentences", "The --password it reads is wrong. --password should be set; --api-key takes precedence over env. Adds a --password arg to the parser."},
	{"flag at the end of a line", "Pass --password\n2. Then run it with --api-key\n12 files changed"},
	{"more names of the values of flags", "app --password PWD --secret PW --token ARG --credentials /config/creds.json --api-key \"$api_key\""},
	{"two names in camel case", `["password","emailVerificationRequired"] ["api_key","organizationIdentifier"]`},
	{"Go code in a sentence", "Not in Go code: `{name: \"secret\", value: applicationSecret}`."},
	{"user and group of a container", "curl -s https://a.dev && docker run -u 1000:1000 app"},
	{"flags in JSON without a value", `["--password","--port","80"]`},
	{"port of a container", "docker run --name mysql -p3306:3306 mysql -p"},
	{"curl without a user", "curl -s https://a.dev:8080/x -H 'Accept: a:b'"},
	{"key of a struct", "client := New(Options{APIKey: key}); const { api_key: key } = config"},
	{"name of a tool", `{"name":"get_api_key","description":"Gets the key","value":"none"}`},
	{"YAML key without a value", "secrets: |\nport: 1"},
	{"encoded URL", "https://a.dev/?u=https%3A%2F%2Fb.dev%2Fkey%3A1"},
	{"UUID of digits", "20945334-9714-4835-9186-123976611848"},
	{"traceparent of digits", "00-047cbca448803e0e5ed829e045487911-3558174113473922-01"},
}

func TestRedactCorpus(t *testing.T) {
	t.Parallel()
	for _, tt := range redacttest.Corpus {
		t.Run("redacts "+tt.Name, func(t *testing.T) {
			t.Parallel()
			got := redact.New().Redact(tt.In)
			assert.Equal(t, tt.Want, got)
			assert.Equal(t, got, redact.New().Redact(got), "a second pass changes nothing")
			if json.Valid([]byte(tt.In)) {
				assert.True(t, json.Valid([]byte(got)), "JSON stays JSON")
			}
		})
	}
	for _, tt := range negatives {
		t.Run("keeps "+tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.in, redact.New().Redact(tt.in))
		})
	}
}

// The digits of a rate or an average can pass for a card number.
func TestRedactKeepsFractions(t *testing.T) {
	t.Parallel()
	for a := 1; a < 200; a++ {
		for _, b := range []int{3, 7, 11, 13, 17, 200, 1e6 + 3} {
			rate := strconv.FormatFloat(float64(a)/float64(b), 'g', -1, 64)
			for _, text := range []string{
				`{"rate": ` + rate + `, "rates": [` + rate + `, -` + rate + `]}`, "rate=" + rate + " then " + rate + " " + rate + ".",
			} {
				require.Equal(t, text, redact.New().Redact(text))
			}
		}
	}
	for text, want := range map[string]string{
		`{"n": 4111111111111111, "x": 1.5e3}`:      `{"n": "[CARD_1]", "x": 1.5e3}`,
		"rate 0.5454545454545454 4111111111111111": "rate 0.5454545454545454 [CARD_1]",
		"item 1.4111 1111 1111 1111":               "item 1.[CARD_1]",
		"call +1.4155550132":                       "call [PHONE_1]",
		"call 415.555.0132":                        "call [PHONE_1]",
	} {
		assert.Equal(t, want, redact.New().Redact(text))
	}
}

// A redacted number becomes a string, so the document stays JSON.
func TestRedactNumberUnderASecretKey(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `{"password": "[SECRET_1]"}`, redact.New().Redact(`{"password": 12345678}`))
	assert.Equal(t, `{"secret": {"pins": ["[SECRET_1]"]}, "n": 1}`, redact.New().Redact(`{"secret": {"pins": [123456]}, "n": 1}`))
	assert.Equal(t, `["[CARD_1]"]`, redact.New().Redact(`[4111111111111111]`))
}

// A value keeps its placeholder for the life of the Redactor, across calls, and each
// kind counts on its own.
func TestRedactKeepsPlaceholdersStable(t *testing.T) {
	t.Parallel()
	r := redact.New()
	key := "sk-ant-api03-aaaaaaaaaaaaaaaaaaaaaaaa"

	assert.Equal(t, "[SECRET_1] and [EMAIL_1], again [SECRET_1] and [EMAIL_2]",
		r.Redact(key+" and ann@example.com, again "+key+" and bob@example.com"))
	assert.Equal(t, `{"api_key":"[SECRET_1]","to":"[EMAIL_2]","other":"[SECRET_2]"}`,
		r.Redact(`{"api_key":"`+key+`","to":"bob@example.com","other":"sk-ant-api03-bbbbbbbbbbbbbbbbbbbbbbbb"}`))
	assert.Equal(t, "[EMAIL_1]", redact.New().Redact("bob@example.com"), "a new Redactor counts from 1")
}

// Redacting a JSON document keeps it valid JSON.
func TestRedactKeepsJSONValid(t *testing.T) {
	t.Parallel()
	doc := `{"span":{"input":"{\"password\":\"p\\\"w\",\"to\":\"ann@example.com\"}",` +
		`"headers":{"authorization":"Bearer abcdef0123456789abcdef"},` +
		`"pem":"-----BEGIN EC PRIVATE KEY-----\nMHcCAQEE\n-----END EC PRIVATE KEY-----",` +
		`"dsn":"mysql://root:s3cret@db/app","card":"4111111111111111"}}`
	assert.True(t, json.Valid([]byte(doc)))

	redacted := redact.New().Redact(doc)

	assert.True(t, json.Valid([]byte(redacted)), redacted)
	assert.NotContains(t, redacted, "ann@example.com")
	assert.NotContains(t, redacted, "4111111111111111")
	assert.NotContains(t, redacted, "MHcCAQEE")
	assert.NotContains(t, redacted, "s3cret")
}

// Text from a trace must not stop the server: no input takes time that grows faster than its
// length. A text of 16 times the length takes about 16 times as long, and much longer with a
// quadratic rule. A busy machine can slow down one run, so one good run of three is enough.
// The short text has 16 KB because regexp is faster on texts that are shorter still.
func TestRedactTakesLinearTime(t *testing.T) {
	duration := func(text string) time.Duration {
		start := time.Now()
		redact.New().Redact(text)
		return time.Since(start)
	}
	fill := func(part string, size int) string { return strings.Repeat(part, size/len(part)) }
	// A text of size bytes: part, or part and then tail, half and half.
	text := func(part, tail string, size int) string {
		if tail == "" {
			return fill(part, size)
		}
		return fill(part, size/2) + fill(tail, size/2)
	}
	for _, shape := range [][2]string{
		{"token:~~~~~~~~~~~~~~~~~~~~~~~~"}, {"password "}, {`token:"token:\"token:\\\"`}, {`"secret":{"a":`}, {`token:["a",`}, {"secret:[[["},
		{"cookie:"}, {"cookie:a="}, {"-----BEGIN A-----\n"}, {"eyJaaaaaaaa."}, {"http://a:"}, {"a@a.a."}, {"4111 "}, {"id=4111111111111111 "},
		{"+1 2 3 "}, {"0.12345678"}, {`\n`}, {`\`}, {"token=a", "\v"}, {"token=a", "\u00a0"}, {`token="`, "\v"},
		{"--password "}, {`--token "`, "\v"}, {"password: |\n  "}, {"password: |\n  a"}, {"password: |\n  ", " "}, {"token%3D"}, {"%22token%22%3A"}, {"%token="}, {"token: |\\n  a"}, {"token: |\n  a b\n"}, {"--token a"},
		{`["token","`}, {`name: token value: `}, {"curl "}, {"curl -u a:"}, {"curl & \\\n"}, {"mysql "}, {"mysql -p"}, {"mysql -", "\v"},
	} {
		part := shape[0] + shape[1]
		var ratio float64
		for range 3 {
			ratio = float64(duration(text(shape[0], shape[1], 256<<10))) / float64(duration(text(shape[0], shape[1], 16<<10)))
			if ratio < 32 {
				break
			}
		}
		assert.Less(t, ratio, 32.0, "%q", part)
	}
}
