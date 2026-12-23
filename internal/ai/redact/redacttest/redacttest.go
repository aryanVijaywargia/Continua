// Package redacttest holds the corpus of secrets and personal data that the tests of
// redaction, and of what is built on it, share.
package redacttest

import (
	"regexp"
	"strings"
)

// Case is a text with a secret and what a new Redactor makes of it: it replaces what it
// must and keeps the rest.
type Case struct {
	Name string
	In   string
	Want string
}

const pem = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQE\nAASCBKcwggSjAgEA\n-----END PRIVATE KEY-----"

// Corpus has a case of each kind of secret. The placeholders count from 1.
var Corpus = []Case{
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
	{"JSON header name", `{"X-Api-Key":"k1-b7Qz","Authorization":"Bearer eyJ"}`, `{"X-Api-Key":"[SECRET_1]","Authorization":"[SECRET_2]"}`},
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
	{"JSON key that is an email", `{"seen":{"ann@example.com":2}}`, `{"seen":{"[EMAIL_1]":2}}`},
	{"JSON token list", `{"tokens": ["ya29a0AfH6SMB", 3]}`, `{"tokens": ["[SECRET_1]", 3]}`},
	{"JSON key that is a secret", `{"sk-ant-api03-AbCdEfGhIjKlMnOpQrStUvWx": 1}`, `{"[SECRET_1]": 1}`},
	{"JSON cookie", `{"Cookie":"sid=8f2a9c3b7d1e4f6a; theme=dark"}`, `{"Cookie":"[SECRET_1]"}`},
	{"cookie header", "Cookie: sid=8f2a9c3b7d1e4f6a; theme=dark", "Cookie: [SECRET_1]"},
	{"cookie header in a log line", `req "GET / HTTP/1.1\r\nSet-Cookie: sid=8f2a9c3b7d1e; Path=/\r\nHost: a.dev"`, `req "GET / HTTP/1.1\r\nSet-Cookie: [SECRET_1]\r\nHost: a.dev"`},
	{"authorization header with a token", "Authorization: Token 9944b09199c62bcf9418", "Authorization: Token [SECRET_1]"},
	{"object under a secret key", `{"secret":{"type":"opaque","value":"hunter2hunter2","old":["tr0ub4dor&3"]}}`,
		`{"secret":{"type":"opaque","value":"[SECRET_1]","old":["[SECRET_2]"]}}`},
	{"object under a secret key in a log line", `got {"secret":{"value":"hunter2hunter2"},"n":1} ok`, `got {"secret":{"value":"[SECRET_1]"},"n":1} ok`},
	{"cut JSON, number", `{"password": 12345678, "note": "cu`, `{"password": [SECRET_1], "note": "cu`},
	{"cut JSON, list", `{"password": ["hunter2hunter2", "tr0ub4dor&3"`, `{"password": ["[SECRET_1]", "[SECRET_2]"`},
	{"cut JSON, object", `{"secret":{"value":"hunter2hunter2","more":"tr0ub4dor&3 and`, `{"secret":{"value":"[SECRET_1]","more":"[SECRET_2]`},
	{"cut JSON, value", `{"user":"ann","password":"correct horse batt`, `{"user":"ann","password":"[SECRET_1]`},
	{"cut JSON in a JSON string", `{"msg":"{\"password\": \"hunter2\\\"hunter2\", \"n\": 1`, `{"msg":"{\"password\": \"[SECRET_1]\", \"n\": 1`},
	{"cut JSON in JSON strings", `{"msg":"{\\\"password\\\": \\\"hunter2hunter2\\\"}`, `{"msg":"{\\\"password\\\": \\\"[SECRET_1]\\\"}`},
	{"cut private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAq7BFUAd0...[truncated]", "[SECRET_1]...[truncated]"},
	{"cut URL password", "dsn postgres://continua:hunter2hunt...[truncated]", "dsn postgres://continua:[SECRET_1]...[truncated]"},
	{"DB_PASS", "DB_PASS=hunter2hunter2", "DB_PASS=[SECRET_1]"},
	{"pwd", `{"pwd":"hunter2hunter2"}`, `{"pwd":"[SECRET_1]"}`},
	{"camel case key", "dbPass: hunter2hunter2", "dbPass: [SECRET_1]"},
	{"Python bytes", "password=b'hunter2hunter2'", "password=b'[SECRET_1]'"},
	{"phone number with one dash", "call 415 555-0132", "call [PHONE_1]"},
	{"Authorization with another scheme", "Authorization: Bot MTk4NjIyNDgzNDcxOTI1MjQ4.Cl2FMQ", "Authorization: Bot [SECRET_1]"},
	{"AWS signature", "X-Amz-Signature=5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7&x=1", "X-Amz-Signature=[SECRET_1]&x=1"},
	{"Azure SAS signature", "?sv=2020&sig=abcDEF123%2Bxyz&se=1", "?sv=2020&sig=[SECRET_1]&se=1"},
	{"jwt key", `{"jwt":"abc.def.ghi"}`, `{"jwt":"[SECRET_1]"}`},
	{"GitLab token", "GITLAB=glpat-" + "Ab3dEf6hIj9kLm2nOp5q", "GITLAB=[SECRET_1]"},
	{"Slack webhook", "post https://hooks.slack.com/services/" + "T00000000/B00000000/XXXXXXXXXXXXXXXXXXXXXXXX", "post https://[SECRET_1]"},
	{"YAML block", "user: ann\nsecret: |\n  hunter2\n  tr0ub4dor\nport: 1", "user: ann\nsecret: |\n  [SECRET_1]\nport: 1"},
	{"YAML block in a JSON string", `{"file":"db:\n  password: >-\n    hunter2 hunter3\n  port: 1"}`, `{"file":"db:\n  password: >-\n    [SECRET_1]\n  port: 1"}`},
	{"YAML block in a log line", `body="password: |\n  hunter2\nport: 1"`, `body="password: |\n  [SECRET_1]\nport: 1"`},
	// xyz1 has no 4 hex digits, which a random id in the output of a tool can have too.
	{"URL-encoded query", "/login?next=%2Fcb%3Fapi_key%3Dhunter2%26access_token%3Dxyz1%26x%3D1", "/login?next=%2Fcb%3Fapi_key%3D[SECRET_1]%26access_token%3D[SECRET_2]%26x%3D1"},
	{"URL-encoded JSON", "q=%7B%22password%22%3A%22hunter2%22%7D", "q=%7B%22password%22%3A%22[SECRET_1]%22%7D"},
	{"flags", "run --password hunter2 --token 'abc123def456' --api-key abcdef -v", "run --password [SECRET_1] --token '[SECRET_2]' --api-key [SECRET_3] -v"},
	{"flags in JSON", `{"argv":["app","--password","hunter2","--port","80"]}`, `{"argv":["app","--password","[SECRET_1]","--port","80"]}`},
	{"flags in a Python list", `['app', '--password', 'hunter2']`, `['app', '--password', '[SECRET_1]']`},
	{"digits as the password of mysql", "mysql -u root -p12345678 app", "mysql -u root -p[SECRET_1] app"},
	{"password of mysql", "mysql -h db -u root -phunter2 app", "mysql -h db -u root -p[SECRET_1] app"},
	{"user of curl", `curl -s "https://a.dev/x?a=1&b=2" -u "ann:hunter2"`, `curl -s "https://a.dev/x?a=1&b=2" -u "ann:[SECRET_1]"`},
	{"header as a name and a value", `{"headers":[{"name":"X-Api-Key","value":"hunter2"},{"name":"Accept","value":"text/html"}]}`,
		`{"headers":[{"name":"X-Api-Key","value":"[SECRET_1]"},{"name":"Accept","value":"text/html"}]}`},
	{"header as a name and a value in Python", `[{'name': 'X-Api-Key', 'value': 'hunter2'}]`, `[{'name': 'X-Api-Key', 'value': '[SECRET_1]'}]`},
	{"variable in YAML", "env:\n  - name: DB_PASSWORD\n    value: hunter2\n  - name: PORT\n    value: 80", "env:\n  - name: DB_PASSWORD\n    value: [SECRET_1]\n  - name: PORT\n    value: 80"},
	{"attribute of OpenTelemetry", `{"key":"api_key","value":{"stringValue":"hunter2"}}`, `{"key":"api_key","value":{"stringValue":"[SECRET_1]"}}`},
	{"headers as pairs", `[["Cookie","sid=8f2a"],["Accept","text/html"]]`, `[["Cookie","[SECRET_1]"],["Accept","text/html"]]`},
	{"headers as pairs in Python", `[(b'x-api-key', b'hunter2'), ('accept', '*/*')]`, `[(b'x-api-key', b'[SECRET_1]'), ('accept', '*/*')]`},
	{"keys in a block", "tokens: |\n  api_key: hunter2abc\n  password: hunter3", "tokens: |\n  api_key: [SECRET_1]\n  password: [SECRET_2]"},
	{"cookie in a block", "secrets: |\n  Cookie: sid=8f2a9c3b\n  password: hunter2", "secrets: |\n  Cookie: [SECRET_1]\n  password: [SECRET_2]"},
	{"YAML block at the end of a string in cut JSON", `{"yaml":"secret: |\n  hunter2 \"a\"","other":"cu`, `{"yaml":"secret: |\n  [SECRET_1]","other":"cu`},
	{"percent before a key", "disk 100%password=hunter2 LIKE '%access_token=ab12%'", "disk 100%password=[SECRET_1] LIKE '%access_token=[SECRET_2]'"},
	{"two mysql commands", "mysql -phunter2 a < x && mysql -h db -phunter3 b", "mysql -p[SECRET_1] a < x && mysql -h db -p[SECRET_2] b"},
	{"curl over two lines", "curl https://a.dev \\\n  -u ann:hunter2", "curl https://a.dev \\\n  -u ann:[SECRET_1]"},
	{"Authorization in YAML", "- name: Authorization\n  value: Bearer hunter2xyz", "- name: Authorization\n  value: Bearer [SECRET_1]"},
	{"variable in one line of YAML", "- {name: DB_PASSWORD, value: hunter2 }", "- {name: DB_PASSWORD, value: [SECRET_1] }"},
	{"variable in cut JSON", `[{"name":"DB_PASSWORD","value":12345678 },{"na`, `[{"name":"DB_PASSWORD","value":[SECRET_1] },{"na`},
	{"flags with words", "docker login -u ann --password hunterpass registry.dev; x --token abcdefghijklmnopqrstuv prod; y --password HUNTER", "docker login -u ann --password [SECRET_1] registry.dev; x --token [SECRET_2] prod; y --password [SECRET_3]"},
	{"flag before a tab and a line", "a --password\thunter2\nb --password\nhunter3", "a --password\t[SECRET_1]\nb --password\n[SECRET_2]"},
	{"flag with a slash", "aws --secret-access-key /bPx/RfiCYEXAMPLEKEY1", "aws --secret-access-key [SECRET_1]"},
	{"pairs of tokens", `[["X-Api-Key","tok_8f2a9c3b1d"],["X-Api-Key","abcdefghijklmnopqrstuvwx"]]`, `[["X-Api-Key","[SECRET_1]"],["X-Api-Key","[SECRET_2]"]]`},
	{"secrets with a dollar", `[('password', '$2b$12$abcdefgh'), {'name': 'DB_PASSWORD', 'value': '$ecret123'}]`, `[('password', '[SECRET_1]'), {'name': 'DB_PASSWORD', 'value': '[SECRET_2]'}]`},
	{"NAME=\"...\" after a flag", "docker build --secret DB_PWD=\"hunter2 x\" --secret id=\"npmrc\" --secret other='hunter3' .", "docker build --secret DB_PWD=\"[SECRET_1]\" --secret id=\"npmrc\" --secret other='[SECRET_2]' ."},
	{"NAME=\"...\" on the line after a flag", "Flags: --api-key\nS3_SECRET_KEY='hunter2x9y8'", "Flags: --api-key\nS3_SECRET_KEY='[SECRET_1]'"},
	{"padding before the quote of a string", `log "--password aHVudGVyMg=" "b"`, `log "--password [SECRET_1]" "b"`},
	{"words with an email after a flag", `app --password "hunter2 ann@a.dev"`, `app --password "[SECRET_1]"`},
	{"PEM block over lines in a .env file", "PRIVATE_KEY=\"" + pem + "\"\nTLS_PRIVATE_KEY=" + pem + "x\nPORT=1", "PRIVATE_KEY=\"[SECRET_1]\"\nTLS_PRIVATE_KEY=[SECRET_1]x\nPORT=1"},
	{"PEM block over lines as a name and a value", "- name: TLS_PRIVATE_KEY\n  value: \"" + pem + "\"\n- {name: 'private_key', value: `" + pem + "`}", "- name: TLS_PRIVATE_KEY\n  value: \"[SECRET_1]\"\n- {name: 'private_key', value: `[SECRET_1]`}"},
	{"PEM block with a wrong indent in a YAML block", "tls_secret: |\n  " + pem + "\nport: 1", "tls_secret: |\n  [SECRET_1]\nport: 1"},
	{"URL with a comma in the password, after a flag", "run --credentials postgres://ann:pa,hunter2@db/app --password\tredis://:x;hunter3@h", "run --credentials postgres://ann:[SECRET_1]@db/app --password\t[SECRET_2];hunter3@h"},
	{"PEM block after an encoded sign", "private_key%3D%20" + pem, "private_key%3D%20[SECRET_1]"},
	{"PEM block in backticks", "password: `" + pem + "`", "password: `[SECRET_1]`"},
	{"PGP block cut on its line", `{"private_key":"-----BEGIN PGP PRIVATE KEY BLOCK-----\nVersion: GnuPG v2 (Linux)\n\nlQOYBFabcdef0123` + "\nport: 1", `{"private_key":"[SECRET_1]` + "\nport: 1"},
	{"private key cut on its line", `{"private_key":"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQE` + "\nINFO server started, ann logged in", `{"private_key":"[SECRET_1]` + "\nINFO server started, ann logged in"},
	{"encoded query with a URL", "/cb?state=access_token%3Dhunter2abc%26to%3Dhttps://b.dev/x", "/cb?state=access_token%3D[SECRET_1]%26to%3Dhttps://b.dev/x"},
	{"encoded query in links", `[a](https://a.dev/?u=api_key%3Dhunter2abc) "https://a.dev/?u=api_key%3DaGVsbG8gd29ybGQ=" DB_SECRET%3Dredis://ann:hunter2@db`, `[a](https://a.dev/?u=api_key%3D[SECRET_1] "https://a.dev/?u=api_key%3D[SECRET_2]" DB_SECRET%3D[SECRET_3]`},
	{"cut GitHub token", "ghp_Ab3dEf6hIj9kLm2nOp...[truncated]", "[SECRET_1]...[truncated]"},
}

var placeholder = regexp.MustCompile(`\[[A-Z]+_\d+\]`)

// Secrets returns the parts of In that Want replaces.
func (c *Case) Secrets() []string {
	kept := placeholder.Split(c.Want, -1)
	rest := strings.TrimPrefix(c.In, kept[0])
	secrets := make([]string, 0, len(kept)-1)
	for _, text := range kept[1:] {
		end := len(rest)
		if text != "" {
			end = strings.Index(rest, text)
		}
		secrets = append(secrets, rest[:end])
		rest = rest[end+len(text):]
	}
	return secrets
}

// Part returns a part of a secret that text shows: 8 characters of it, or the whole of a
// shorter one. It returns "" when text shows none.
func (c *Case) Part(text string) string {
	for _, secret := range c.Secrets() {
		for i := 0; i <= max(0, len(secret)-8); i++ {
			if part := secret[i:min(len(secret), i+8)]; strings.Contains(text, part) {
				return part
			}
		}
	}
	return ""
}
