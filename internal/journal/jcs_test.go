package journal

import "testing"

func TestCanonical(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{`{"b":1,"a":[true,null,"x"]}`, `{"a":[true,null,"x"],"b":1}`},
		{`[1.0, 1e21, 1e-7, 0.000001, -0, 123456789012345680000]`, `[1,1e+21,1e-7,0.000001,0,123456789012345680000]`},
		{`"é \n\u001f/"`, "\"é \\n\\u001f/\""},
		// RFC 8785 orders keys by UTF-16 code units: U+FB33 sorts after U+1F600's surrogates.
		{`{"דּ":1,"😀":2,"a":3}`, "{\"a\":3,\"\U0001F600\":2,\"דּ\":1}"},
	} {
		got, err := Canonical([]byte(tc.in))
		if err != nil || string(got) != tc.want {
			t.Errorf("Canonical(%s) = %s, %v; want %s", tc.in, got, err, tc.want)
		}
	}
}

func TestArgsHashIgnoresFormatting(t *testing.T) {
	t.Parallel()
	a, err := ArgsHash([]byte(`{"path":"/tmp/x","n":2.0}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ArgsHash([]byte(`{ "n": 2, "path": "/tmp/x" }`))
	if err != nil {
		t.Fatal(err)
	}
	empty, _ := ArgsHash(nil)
	braces, _ := ArgsHash([]byte(`{}`))
	if a != b || empty != braces {
		t.Fatalf("hashes differ: %s %s, %s %s", a, b, empty, braces)
	}
}
