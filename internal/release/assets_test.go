package release

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

func TestArchiveName(t *testing.T) {
	t.Parallel()
	cases := []struct{ binary, goos, goarch, want string }{
		{"ralph", "linux", "amd64", "ralph_v1.2.3_linux_amd64.tar.gz"},
		{"ralph", "linux", "arm64", "ralph_v1.2.3_linux_arm64.tar.gz"},
		{"ralph", "darwin", "amd64", "ralph_v1.2.3_darwin_amd64.tar.gz"},
		{"ralph", "darwin", "arm64", "ralph_v1.2.3_darwin_arm64.tar.gz"},
		{"ralph", "windows", "amd64", "ralph_v1.2.3_windows_amd64.zip"},
		{"ralph", "windows", "arm64", "ralph_v1.2.3_windows_arm64.zip"},
		{"ralph-next", "linux", "amd64", "ralph-next_v1.2.3_linux_amd64.tar.gz"},
	}
	for _, c := range cases {
		got, err := ArchiveName(c.binary, "v1.2.3", c.goos, c.goarch)
		if err != nil || got != c.want {
			t.Errorf("ArchiveName(%q, %s/%s) = %q, %v; want %q", c.binary, c.goos, c.goarch, got, err, c.want)
		}
	}
	for _, p := range [][2]string{{"freebsd", "amd64"}, {"linux", "386"}} {
		_, err := ArchiveName("ralph", "v1.2.3", p[0], p[1])
		if err == nil || !strings.Contains(err.Error(), p[0]+"/"+p[1]) {
			t.Errorf("ArchiveName(%v) error = %v", p, err)
		}
	}
	if _, err := ArchiveName("ralph", "dev", "linux", "amd64"); err == nil || !strings.Contains(err.Error(), `"dev"`) {
		t.Errorf("non-release tag: %v", err)
	}
}

func hashOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestParseChecksums(t *testing.T) {
	t.Parallel()
	a, b := hashOf("a"), hashOf("b")
	good := a + "  ralph_v1.2.3_linux_amd64.tar.gz\n" + b + "  ralph_v1.2.3_windows_amd64.zip\n"
	sums, err := ParseChecksums(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 2 || sums["ralph_v1.2.3_linux_amd64.tar.gz"] != a || sums["ralph_v1.2.3_windows_amd64.zip"] != b {
		t.Errorf("sums = %v", sums)
	}

	star, err := ParseChecksums(strings.NewReader(a + " *bin.tar.gz\n\n" + b + "  *other.zip\n"))
	if err != nil || star["bin.tar.gz"] != a || star["other.zip"] != b {
		t.Errorf("star prefix: %v, %v", star, err)
	}

	bad := map[string]string{
		"one space":   a + " file\n",
		"three space": a + "   file\n",
		"uppercase":   strings.ToUpper(a) + "  file\n",
		"short hash":  a[:63] + "  file\n",
		"path":        a + "  dir/file\n",
		"backslash":   a + "  dir\\file\n",
		"duplicate":   a + "  file\n" + b + "  file\n",
		"empty":       "",
		"blank only":  "\n\n",
		"no name":     a + "  \n",
		"crlf":        a + "  file\r\n",
		"oversized":   strings.Repeat("\n", 1<<20+1),
		"star only":   a + " *\n",
		"non-hex":     strings.Repeat("g", 64) + "  file\n",
	}
	for name, in := range bad {
		if _, err := ParseChecksums(strings.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestVerify(t *testing.T) {
	t.Parallel()
	sums := map[string]string{"f": hashOf("x")}
	if err := Verify(sums, "f", hashOf("x")); err != nil {
		t.Errorf("good: %v", err)
	}
	if err := Verify(sums, "f", hashOf("y")); err == nil || err.Error() != "checksum mismatch for f" {
		t.Errorf("mismatch: %v", err)
	}
	if err := Verify(sums, "g", hashOf("x")); err == nil || err.Error() != "no checksum listed for g" {
		t.Errorf("missing: %v", err)
	}
}

type entry struct {
	name     string
	body     string
	typeflag byte
	link     string
}

func makeTarGz(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		flag := e.typeflag
		if flag == 0 {
			flag = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: flag, Mode: 0o755, Linkname: e.link}
		if flag == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if flag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.typeflag == tar.TypeSymlink {
			h.SetMode(os.ModeSymlink | 0o777)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func extract(data []byte, goos string, max int64) (string, error) {
	var out bytes.Buffer
	err := ExtractBinary(bytes.NewReader(data), int64(len(data)), goos, "ralph", &out, max)
	return out.String(), err
}

func TestExtractBinary(t *testing.T) {
	t.Parallel()
	payload := strings.Repeat("\x00binary\xff", 500)

	if got, err := extract(makeTarGz(t, entry{name: "ralph", body: payload}), "linux", 1<<20); err != nil || got != payload {
		t.Errorf("tar.gz: err=%v, match=%v", err, got == payload)
	}
	if got, err := extract(makeZip(t, entry{name: "ralph.exe", body: payload}), "windows", 1<<20); err != nil || got != payload {
		t.Errorf("zip: err=%v, match=%v", err, got == payload)
	}
	if got, err := extract(makeTarGz(t, entry{name: "ralph", body: payload}), "darwin", int64(len(payload))); err != nil || got != payload {
		t.Errorf("exact cap: err=%v", err)
	}

	tarBad := map[string][]entry{
		"extra file":     {{name: "ralph", body: "x"}, {name: "README", body: "y"}},
		"missing":        {{name: "other", body: "x"}},
		"empty archive":  {},
		"dotdot":         {{name: "../ralph", body: "x"}},
		"dotdot only":    {{name: "..", body: "x"}},
		"subdirectory":   {{name: "dir/ralph", body: "x"}},
		"dot prefix":     {{name: "./ralph", body: "x"}},
		"symlink member": {{name: "ralph", typeflag: tar.TypeSymlink, link: "/bin/sh"}},
		"symlink extra":  {{name: "ralph", body: "x"}, {name: "other", typeflag: tar.TypeSymlink, link: "ralph"}},
		"hardlink":       {{name: "ralph", typeflag: tar.TypeLink, link: "other"}},
		"duplicate":      {{name: "ralph", body: "x"}, {name: "ralph", body: "y"}},
		"wrong os name":  {{name: "ralph.exe", body: "x"}},
	}
	for name, es := range tarBad {
		if _, err := extract(makeTarGz(t, es...), "linux", 1<<20); err == nil {
			t.Errorf("tar.gz %s: accepted", name)
		}
	}
	if _, err := extract(makeTarGz(t, entry{name: "ralph", body: payload}), "linux", int64(len(payload))-1); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("tar.gz over cap: %v", err)
	}
	if _, err := extract([]byte("not an archive"), "linux", 10); err == nil {
		t.Error("garbage tar.gz accepted")
	}

	zipBad := map[string][]entry{
		"extra file":     {{name: "ralph.exe", body: "x"}, {name: "README", body: "y"}},
		"missing":        {{name: "other.exe", body: "x"}},
		"dotdot":         {{name: "../ralph.exe", body: "x"}},
		"subdirectory":   {{name: "dir/ralph.exe", body: "x"}},
		"backslash":      {{name: "dir\\ralph.exe", body: "x"}},
		"symlink member": {{name: "ralph.exe", body: "target", typeflag: tar.TypeSymlink}},
		"duplicate":      {{name: "ralph.exe", body: "x"}, {name: "ralph.exe", body: "y"}},
	}
	for name, es := range zipBad {
		if _, err := extract(makeZip(t, es...), "windows", 1<<20); err == nil {
			t.Errorf("zip %s: accepted", name)
		}
	}
	if _, err := extract(makeZip(t, entry{name: "ralph.exe", body: payload}), "windows", int64(len(payload))-1); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("zip over cap: %v", err)
	}
	if _, err := extract([]byte("not an archive"), "windows", 10); err == nil {
		t.Error("garbage zip accepted")
	}
}

func TestExtractBinaryNames(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	data := makeTarGz(t, entry{name: "ralph-next", body: "x"})
	if err := ExtractBinary(bytes.NewReader(data), int64(len(data)), "linux", "ralph-next", &out, 10); err != nil || out.String() != "x" {
		t.Errorf("custom binary: %v %q", err, out.String())
	}
	if _, err := extract(makeTarGz(t, entry{name: "ralph", body: "x", typeflag: tar.TypeDir}), "linux", 10); err == nil {
		t.Error("directory member accepted")
	}
}
