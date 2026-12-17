package redact_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/ai/redact/redacttest"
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
}

func TestRedactCorpus(t *testing.T) {
	t.Parallel()
	for _, tt := range redacttest.Corpus {
		t.Run("redacts "+tt.Name, func(t *testing.T) {
			t.Parallel()
			got := redact.New().Redact(tt.In)
			assert.Equal(t, tt.Want, got)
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
