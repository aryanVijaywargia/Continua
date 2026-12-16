package redact_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/ai/redact"
)

// The corpus: each positive replaces what it must and keeps the rest; each negative
// comes back unchanged. Every case runs on a new Redactor, so placeholders count from 1.
var positives = []struct {
	name string
	in   string
	want string
}{
	{"Anthropic key", "key sk-ant-api03-AbCdEfGhIjKlMnOpQrStUvWx-yz012345 here", "key [SECRET_1] here"},
	{"OpenRouter key", `"sk-or-v1-0123456789abcdef0123456789abcdef"`, `"[SECRET_1]"`},
	{"OpenAI key in an env line", "OPENAI_API_KEY=sk-proj-Ab12Cd34Ef56Gh78Ij90Kl12", "OPENAI_API_KEY=[SECRET_1]"},
	{"AWS access key id", "aws AKIAIOSFODNN7EXAMPLE ok", "aws [SECRET_1] ok"},
	{"GitHub token", "token ghp_16C7e42F292c6912E7710c838347Ae178B4a", "token [SECRET_1]"},
	{"Google API key", "AIzaSyD-9tSrke72PouQMnMX-a7eZSW0jkFMBWY", "[SECRET_1]"},
	{"JWT", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"[SECRET_1]"},
	{"PEM block", "a\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\nq7BFUAd0\n-----END RSA PRIVATE KEY-----\nb",
		"a\n[SECRET_1]\nb"},
	{"PEM block in a JSON string", `{"key":"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg\n-----END PRIVATE KEY-----"}`,
		`{"key":"[SECRET_1]"}`},
	{"bearer header", "Authorization: Bearer abcdef0123456789abcdef", "Authorization: Bearer [SECRET_1]"},
	{"basic header", "Authorization: Basic dXNlcjpwYXNzd29yZA==", "Authorization: Basic [SECRET_1]"},
	{"URL password", "dsn postgres://continua:hunter2@db.internal:5432/app", "dsn postgres://continua:[SECRET_1]@db.internal:5432/app"},
	{"JSON password", `{"user":"ann","password":"hunter2"}`, `{"user":"ann","password":"[SECRET_1]"}`},
	{"JSON key with an escaped quote", `{"api_key": "a\"b"}`, `{"api_key": "[SECRET_1]"}`},
	{"JSON header name", `{"X-Api-Key":"k1","Authorization":"Bearer eyJ"}`, `{"X-Api-Key":"[SECRET_1]","Authorization":"[SECRET_2]"}`},
	{"JSON inside a JSON string", `{"input":"{\"access_token\":\"ya29.a0AfH6\",\"n\":1}"}`,
		`{"input":"{\"access_token\":\"[SECRET_1]\",\"n\":1}"}`},
	{"token in a query string", "GET /cb?code=1&access_token=ya29a0AfH6SMB&state=x", "GET /cb?code=1&access_token=[SECRET_1]&state=x"},
	{"client secret assignment", "client_secret = Zm9vYmFy", "client_secret = [SECRET_1]"},
	{"email", "mail ann.lee+ops@example.co.uk now", "mail [EMAIL_1] now"},
	{"US phone numbers", "call (555) 123-4567 or 555.987.6543", "call [PHONE_1] or [PHONE_2]"},
	{"phone with a country code", `{"phone":"+1-555-123-4567"}`, `{"phone":"[PHONE_1]"}`},
	{"international phone", "ring +44 20 7946 0958 today", "ring [PHONE_1] today"},
	{"Visa card", "card 4111 1111 1111 1111 exp 12/29", "card [CARD_1] exp 12/29"},
	{"Mastercard with dashes", "5500-0000-0000-0004", "[CARD_1]"},
	{"Amex", "amex 378282246310005.", "amex [CARD_1]."},
	{"email after a JSON escape", `{"msg":"hi\nalice@example.com"}`, `{"msg":"hi\n[EMAIL_1]"}`},
	{"email after a tab escape", `{"msg":"\tbob@example.org"}`, `{"msg":"\t[EMAIL_1]"}`},
	{"email after an escape in a log line", `msg="hi\nalice@example.com"`, `msg="hi\n[EMAIL_1]"`},
	{"OpenAI key after a JSON escape", `{"msg":"\nsk-proj-abcdefghijklmnopqrstuvwx"}`, `{"msg":"\n[SECRET_1]"}`},
	{"AWS key after a JSON escape", `{"msg":"\nAKIAABCDEFGHIJKLMNOP"}`, `{"msg":"\n[SECRET_1]"}`},
	{"GitHub token after a JSON escape", `{"msg":"\nghp_abcdefghijklmnopqrstuvwxyz0123456789"}`, `{"msg":"\n[SECRET_1]"}`},
	{"JWT after an escape in a log line", `log "\neyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop"`, `log "\n[SECRET_1]"`},
	{"Python dict password", `{'password': 'hunter2secret'}`, `{'password': '[SECRET_1]'}`},
	{"password with a colon", "password: hunter2secret", "password: [SECRET_1]"},
	{"API key header", "x-api-key: abcdefghijklmnop1234", "x-api-key: [SECRET_1]"},
	// Split, so no secret scanner takes the test value for a live Stripe key.
	{"Stripe key", "stripe sk_" + "live_abcdefghijklmnopqrstuvwx", "stripe [SECRET_1]"},
	{"digit password", "pin password=12345678", "pin password=[SECRET_1]"},
	{"JSON password that is a number", `{"password": 12345678}`, `{"password": "[SECRET_1]"}`},
	{"JSON token list", `{"tokens": ["ya29a0AfH6SMB", 3]}`, `{"tokens": ["[SECRET_1]", 3]}`},
}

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
}

func TestRedactCorpus(t *testing.T) {
	t.Parallel()
	for _, tt := range positives {
		t.Run("redacts "+tt.name, func(t *testing.T) {
			t.Parallel()
			got := redact.New().Redact(tt.in)
			assert.Equal(t, tt.want, got)
			if json.Valid([]byte(tt.in)) {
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

// A command line has a secret in the argument after its flag, which no pattern for text
// finds.
func TestRedactArgs(t *testing.T) {
	assert.Equal(t,
		[]string{"npx", "-y", "server", "--api-key", "[SECRET_1]", "--password", "[SECRET_2]", "--token=[SECRET_1]",
			"postgres://me:[SECRET_2]@db/app", "--max-tokens", "4096", "--secret=", "x", "token", "/srv"},
		redact.New().RedactArgs([]string{"npx", "-y", "server", "--api-key", "k1", "--password", "hunter2", "--token=k1",
			"postgres://me:hunter2@db/app", "--max-tokens", "4096", "--secret=", "x", "token", "/srv"}))
}
