package release

import "testing"

func mustVersion(t *testing.T, tag string) Version {
	t.Helper()
	v, err := ParseVersion(tag)
	if err != nil {
		t.Fatalf("ParseVersion(%q): %v", tag, err)
	}
	return v
}

func TestParseVersion(t *testing.T) {
	t.Parallel()
	for _, tag := range []string{"v1.2.3", "v0.0.1", "v1.2.3-rc.1", "v1.2.3-alpha"} {
		v, err := ParseVersion(tag)
		if err != nil {
			t.Errorf("ParseVersion(%q): %v", tag, err)
		} else if v.String() != tag {
			t.Errorf("String() = %q, want %q", v.String(), tag)
		}
	}
	for _, tag := range []string{"1.2.3", "v1.2", "v1.2.3+b", "v1.2.3-rc.1+b", "dev", "", "v1.2.3-", "v1.2.3 ", "v99999999999999999999.0.0"} {
		if _, err := ParseVersion(tag); err == nil {
			t.Errorf("ParseVersion(%q) succeeded", tag)
		}
	}
}

func TestCompareOrder(t *testing.T) {
	t.Parallel()
	order := []string{
		"v1.2.3-alpha", "v1.2.3-alpha.1", "v1.2.3-alpha.beta", "v1.2.3-beta", "v1.2.3-beta.2",
		"v1.2.3-beta.11", "v1.2.3-rc.1", "v1.2.3", "v1.2.4", "v1.10.0", "v2.0.0",
	}
	for i, a := range order {
		va := mustVersion(t, a)
		if c := Compare(va, va); c != 0 {
			t.Errorf("Compare(%s, %s) = %d", a, a, c)
		}
		for _, b := range order[i+1:] {
			vb := mustVersion(t, b)
			if Compare(va, vb) != -1 || Compare(vb, va) != 1 {
				t.Errorf("want %s < %s", a, b)
			}
		}
	}
	if Compare(mustVersion(t, "v1.0.0-1"), mustVersion(t, "v1.0.0-01")) != 0 {
		t.Error("numeric identifiers with leading zeros should compare equal")
	}
}
