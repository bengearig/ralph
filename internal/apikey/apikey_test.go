package apikey

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

func generate(t *testing.T) (key, prefix, hash string) {
	t.Helper()
	key, prefix, hash, err := Generate(rand.Reader)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	return key, prefix, hash
}

func TestGenerate(t *testing.T) {
	t.Parallel()
	key, prefix, hash := generate(t)
	other, otherPrefix, otherHash := generate(t)

	if !regexp.MustCompile(`^ralph_[a-z2-7]{8}_[a-z2-7]{52}$`).MatchString(key) {
		t.Fatal("key does not have the documented form")
	}
	if key == other || prefix == otherPrefix || hash == otherHash {
		t.Error("two calls returned the same key, prefix or hash")
	}
	if got, err := Parse(key); err != nil || got != prefix {
		t.Errorf("Parse(key) = %q, %v, want %q", got, err, prefix)
	}
	if err := (domain.APIKey{Name: "n", Prefix: prefix, Hash: hash}).Validate(); err != nil {
		t.Errorf("generated prefix and hash do not validate: %v", err)
	}
	if !Matches(key, hash) {
		t.Error("Matches(key, hash) = false")
	}
	for i := range len(key) {
		changed := []byte(key)
		changed[i] = 'a'
		if key[i] == 'a' {
			changed[i] = 'b'
		}
		if Matches(string(changed), hash) {
			t.Errorf("key with character %d changed matches", i)
		}
	}
	if Matches(key, otherHash) || Matches(key, "") {
		t.Error("key matches a hash that is not its own")
	}
}

// The expected values were computed independently of this package.
func TestGenerateEncoding(t *testing.T) {
	t.Parallel()
	key, prefix, hash, err := Generate(bytes.NewReader(make([]byte, 37)))
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if want := "ralph_aaaaaaaa_" + strings.Repeat("a", 52); key != want || prefix != "aaaaaaaa" {
		t.Errorf("Generate() key = %q, prefix = %q", key, prefix)
	}
	if want := "689a5ee3dc8cce8e824a2603085f71698509bbce1a98ecdc341a043dfa52d6d0"; hash != want {
		t.Errorf("Generate() hash = %q, want %q", hash, want)
	}
}

func TestGenerateReaderError(t *testing.T) {
	t.Parallel()
	broken := errors.New("broken")
	cases := []struct {
		name   string
		random io.Reader
		want   error
	}{
		{"failing", iotest.ErrReader(broken), broken},
		{"empty", strings.NewReader(""), io.EOF},
		{"short", strings.NewReader("too short"), io.ErrUnexpectedEOF},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			key, prefix, hash, err := Generate(tc.random)
			if !errors.Is(err, tc.want) {
				t.Errorf("Generate() error = %v, want %v", err, tc.want)
			}
			if key != "" || prefix != "" || hash != "" {
				t.Error("Generate() returned values with an error")
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	t.Parallel()
	prefix := "abcdefgh"
	secret := strings.Repeat("s", 52)
	valid := "ralph_" + prefix + "_" + secret
	if got, err := Parse(valid); err != nil || got != prefix {
		t.Fatalf("Parse(valid) = %q, %v", got, err)
	}
	cases := []struct{ name, in string }{
		{"empty", ""},
		{"wrong scheme", "other_" + prefix + "_" + secret},
		{"no scheme", prefix + "_" + secret},
		{"short prefix", "ralph_abcdefg_" + secret},
		{"long prefix", "ralph_abcdefghi_" + secret},
		{"short secret", valid[:len(valid)-1]},
		{"long secret", valid + "s"},
		{"uppercase", strings.ToUpper(valid)},
		{"uppercase secret", "ralph_" + prefix + "_" + strings.Repeat("S", 52)},
		{"outside base32", "ralph_" + prefix + "_" + strings.Repeat("1", 52)},
		{"padding", valid[:len(valid)-1] + "="},
		{"wrong separator", "ralph_" + prefix + "-" + secret},
		{"extra part", valid + "_extra"},
		{"leading space", " " + valid},
		{"trailing space", valid + " "},
		{"trailing newline", valid + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Parse(tc.in)
			if got != "" || !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("Parse() = %q, %v, want ErrInvalid", got, err)
			}
			if want := "invalid input: not a ralph API key"; err.Error() != want {
				t.Errorf("error = %q, want the fixed message %q", err, want)
			}
		})
	}
}

func TestParseExpiry(t *testing.T) {
	t.Parallel()
	valid := []struct {
		in   string
		want time.Duration
	}{
		{"1d", 24 * time.Hour},
		{"90d", 90 * 24 * time.Hour},
		{"106751d", 106751 * 24 * time.Hour},
		{"12h", 12 * time.Hour},
		{"1h30m", 90 * time.Minute},
	}
	for _, tc := range valid {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			if got, err := ParseExpiry(tc.in); err != nil || got != tc.want {
				t.Errorf("ParseExpiry(%q) = %v, %v, want %v", tc.in, got, err, tc.want)
			}
		})
	}

	_, want := ParseExpiry("")
	invalid := []string{
		"", "d", "0", "0d", "0h", "-1d", "-1h", "+1d", "1.5d", "1d12h", "90", "90D", " 1d", "1d ",
		"106752d", "99999999999999999999d", "2562048h", "ralph_abcdefgh_" + strings.Repeat("d", 52),
	}
	for _, in := range invalid {
		t.Run("invalid "+in, func(t *testing.T) {
			t.Parallel()
			got, err := ParseExpiry(in)
			if got != 0 || !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ParseExpiry(%q) = %v, %v, want ErrInvalid", in, got, err)
			}
			if err.Error() != want.Error() {
				t.Errorf("error %q differs by input", err)
			}
		})
	}
}

func TestRedact(t *testing.T) {
	t.Parallel()
	key, prefix, _ := generate(t)
	other, otherPrefix, _ := generate(t)
	kept := "ralph_" + prefix + "_REDACTED"
	cases := []struct{ name, in, want string }{
		{"no key", "/v1/keys/" + prefix + "/revoke", "/v1/keys/" + prefix + "/revoke"},
		{"a key", "/v1/keys/" + key + "/revoke", "/v1/keys/" + kept + "/revoke"},
		{"part of a key", key[:len(key)-20], kept},
		{"upper case", strings.ToUpper(key), strings.ToUpper("ralph_"+prefix) + "_REDACTED"},
		{"two keys", key + "/" + other, kept + "/ralph_" + otherPrefix + "_REDACTED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Redact(tc.in); got != tc.want {
				t.Errorf("Redact() = %q, want %q", got, tc.want)
			}
		})
	}
}
