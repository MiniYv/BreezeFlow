package obs

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestMaskSensitiveTextNoPlaintextLeak(t *testing.T) {
	secrets := []string{
		"SuperSecretBearerToken99887766",
		"dXNlcjpzdXBlcl9zZWNyZXRfcGFzc3dvcmQ=",
		"MyPrivatePassword_123456",
		"my_skey_value_998877",
		"pskey_secret_abcdef123456",
		"superkey_top_secret_987654",
		"stoken_value_secret_554433",
		"cli_secret_value_abcdef1234",
		"MIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgw",
		"0123456789abcdef0123456789abcdef0123456789abcdef",
	}

	cases := []struct {
		name   string
		input  string
		secret string
		want   string
	}{
		{
			name:   "pem private key",
			input:  "loaded -----BEGIN RSA PRIVATE KEY-----\nMIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgw\n-----END RSA PRIVATE KEY----- done",
			secret: secrets[8],
			want:   "***REDACTED_PRIVATE_KEY***",
		},
		{
			name:   "url embedded credentials",
			input:  "dial https://alice:MyPrivatePassword_123456@example.com/api",
			secret: secrets[2],
			want:   "https://alice:My***56@example.com/api",
		},
		{
			name:   "url query sensitive params",
			input:  "GET https://api.example.com/v1?user=42&access_token=SuperSecretBearerToken99887766&sig=abcd1234567890ef&ok=1",
			secret: secrets[0],
			want:   "access_token=Su***66&sig=ab***ef&ok=1",
		},
		{
			name:   "authorization bearer",
			input:  "Authorization: Bearer SuperSecretBearerToken99887766",
			secret: secrets[0],
			want:   "Authorization: Bearer Su***66",
		},
		{
			name:   "authorization basic",
			input:  "Authorization: Basic dXNlcjpzdXBlcl9zZWNyZXRfcGFzc3dvcmQ=",
			secret: secrets[1],
			want:   "Authorization: Basic dX***Q=",
		},
		{
			name:   "bare authorization header",
			input:  "authorization: MyPrivatePassword_123456",
			secret: secrets[2],
			want:   "authorization: My***56",
		},
		{
			name:   "json sensitive keys",
			input:  `{"token":"SuperSecretBearerToken99887766","api_key":"cli_secret_value_abcdef1234","password":"shortpwd","user":"alice"}`,
			secret: secrets[0],
			want:   `"token":"Su***66","api_key":"cl***34","password":"***REDACTED***","user":"alice"`,
		},
		{
			name:   "cookie qq keys",
			input:  "Cookie: uin=o10001; skey=my_skey_value_998877; p_skey=pskey_secret_abcdef123456; superkey=superkey_top_secret_987654; stoken=stoken_value_secret_554433",
			secret: secrets[4],
			want:   "uin=o10001; skey=my***77; p_skey=ps***56; superkey=su***54; stoken=st***33",
		},
		{
			name:   "cli sensitive flags",
			input:  "obrtd --access-token cli_secret_value_abcdef1234 --password=MyPrivatePassword_123456",
			secret: secrets[7],
			want:   "--access-token cl***34 --password=My***56",
		},
		{
			name:   "scrypt hash",
			input:  "stored hash scrypt$0123456789abcdef0123456789abcdef$0123456789abcdef0123456789abcdef0123456789abcdef",
			secret: secrets[9],
			want:   "scrypt$***REDACTED***",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := MaskSensitiveText(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("plaintext secret leaked in %q", got)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, expected to contain %q", got, tc.want)
			}
		})
	}
}

func TestMaskSensitiveTextAntiStarBypass(t *testing.T) {
	// Secrets containing "***" or "REDACTED" must still be masked, never bypassed.
	cases := []struct {
		input string
		leak  string
		want  string
	}{
		{
			input: "token=at_12345678***abcdefghijkl",
			leak:  "12345678",
			want:  "token=at***kl",
		},
		{
			input: `{"secret":"leak***REDACTED***payload"}`,
			leak:  "payload",
			want:  `{"secret":"le***ad"}`,
		},
		{
			input: "Authorization: Bearer my***secret***token***99",
			leak:  "secret",
			want:  "Authorization: Bearer my***99",
		},
		{
			input: "password=*starstart123456",
			leak:  "starstart",
			want:  "password=***REDACTED***",
		},
	}
	for _, tc := range cases {
		got := MaskSensitiveText(tc.input)
		if strings.Contains(got, tc.leak) {
			t.Fatalf("bypass leaked %q in %q", tc.leak, got)
		}
		if got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
		if twice := MaskSensitiveText(got); twice != got {
			t.Fatalf("not idempotent: once=%q twice=%q", got, twice)
		}
	}
}

func TestMaskSensitiveTextStripsANSIAndCRLFInjection(t *testing.T) {
	raw := "\x1b[31mred\x1b[0m\x1b]0;evil-title\x07hello\r\nFAKE [INFO] injected\x00\x07line"
	got := MaskSensitiveText(raw)
	if strings.ContainsAny(got, "\x1b\r\n\x00\x07") {
		t.Fatalf("control/escape chars survived: %q", got)
	}
	if !strings.Contains(got, "redhello FAKE [INFO] injectedline") {
		t.Fatalf("unexpected sanitized text: %q", got)
	}
}

func TestMaskSensitiveTextIdempotencyAndTruncation(t *testing.T) {
	samples := []string{
		"",
		"normal log message without secrets",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"https://u:pass1234567890@host/path?token=abcdef1234567890&p_skey=short&x=1",
		`{"token":"at_12345678***abcdefghijkl","password":"scrypt$0123456789abcdef$0123456789abcdef0123456789abcdef"}`,
		"--api-key secretvalue12345678 --token short",
		"-----BEGIN EC PRIVATE KEY-----\nabc\n-----END EC PRIVATE KEY-----",
		strings.Repeat("x", MaxLogLength+500),
		strings.Repeat("a ", 8180) + "token: SuperSecretValue1234567890 " + strings.Repeat("b", 500),
		strings.Repeat("中", MaxLogLength+100),
	}

	for i, s := range samples {
		once := MaskSensitiveText(s)
		twice := MaskSensitiveText(once)
		if once != twice {
			t.Fatalf("sample %d not idempotent:\nonce=%q\ntwice=%q", i, once[max(0, len(once)-120):], twice[max(0, len(twice)-120):])
		}
		if n := utf8.RuneCountInString(once); n > MaxLogLength {
			t.Fatalf("sample %d exceeded MaxLogLength: %d > %d", i, n, MaxLogLength)
		}
	}

	long := strings.Repeat("z", MaxLogLength+250)
	trunc := MaskSensitiveText(long)
	if !strings.Contains(trunc, "... [truncated ") {
		t.Fatalf("expected truncation marker, got tail %q", trunc[len(trunc)-60:])
	}
}

func TestLoggerConcurrentWritesAndRedaction(t *testing.T) {
	var buf bytes.Buffer
	l := New(Debug, 512, &buf).Scope("sec").With("api_key", "VerySecretApiKey_987654321")

	const goroutines = 12
	const perG = 40
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perG; i++ {
				l.Infof("req=%d-%d Authorization: Bearer SuperSecretToken_%04d_%04d", id, i, id, i)
				l.Raw(fmt.Sprintf("\x1b[32m[INFO] feed=%d-%d skey=RawCookieSecret_%04d\x1b[0m", id, i, id))
			}
		}(g)
	}
	wg.Wait()

	out := buf.String()
	if strings.Contains(out, "VerySecretApiKey_987654321") {
		t.Fatal("sensitive field leaked to console output")
	}
	if strings.Contains(out, "SuperSecretToken_") {
		t.Fatal("bearer token leaked to console output")
	}
	if strings.Contains(out, "RawCookieSecret_") {
		t.Fatal("raw feed secret leaked to console output")
	}

	entries := l.Recent(0, Debug, 0)
	if len(entries) == 0 {
		t.Fatal("expected ring entries")
	}
	for _, e := range entries {
		if strings.Contains(e.Line, "VerySecretApiKey_987654321") ||
			strings.Contains(e.Line, "SuperSecretToken_") ||
			strings.Contains(e.Line, "RawCookieSecret_") ||
			strings.Contains(e.Msg, "RawCookieSecret_") {
			t.Fatalf("secret leaked into ring entry: %+v", e)
		}
	}
}

func TestMaskSensitiveTextPropertyCombinationsIdempotent(t *testing.T) {
	keys := []string{"token", "access_token", "p_skey", "skey", "superkey", "stoken", "password", "api-key", "clientSecret", "x-hub-signature-256", "loginWaterSig"}
	vals := []string{
		"short",
		"exactly10!",
		"eleven_char",
		"at_12345678***abcdefghijkl",
		"***REDACTED***",
		"ab***cd",
		"*starts_with_star_12345",
		"ends_with_star_12345*",
		"scrypt$0123456789abcdef01234567$0123456789abcdef0123456789abcdef01234567",
	}
	for _, k := range keys {
		for _, v := range vals {
			forms := []string{
				fmt.Sprintf("%s=%s", k, v),
				fmt.Sprintf(`{"%s":"%s"}`, k, v),
				fmt.Sprintf("https://u:%s@example.com/p?%s=%s&ok=1", v, k, v),
				fmt.Sprintf("Authorization: Bearer %s %s: %s", v, k, v),
			}
			for _, in := range forms {
				once := MaskSensitiveText(in)
				twice := MaskSensitiveText(once)
				if once != twice {
					t.Fatalf("not idempotent for k=%q v=%q:\nin=%q\nonce=%q\ntwice=%q", k, v, in, once, twice)
				}
			}
		}
	}
}
