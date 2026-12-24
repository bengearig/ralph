package config

import (
	"errors"
	"strings"
	"testing"
)

func validVertex() VertexConfig {
	return VertexConfig{Project: "my-project", Location: "us-central1", Model: "gemini-embedding-001", Dimensions: 768}
}

func TestVertexDefaults(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	want := VertexConfig{Model: "gemini-embedding-001", Dimensions: 768}
	if got := l.Config.Embeddings.Vertex; got != want {
		t.Errorf("defaults = %+v, want %+v", got, want)
	}
}

func TestVertexFromFileAndEnvironment(t *testing.T) {
	t.Parallel()
	file := writeFile(t, t.TempDir(), "extra.yaml", "embeddings:\n  vertex:\n    project: my-project\n    location: europe-west4\n")
	l, err := Load(Sources{ExtraFile: file, Environ: []string{"RALPH_EMBEDDINGS__VERTEX__DIMENSIONS=1536"}})
	if err != nil {
		t.Fatal(err)
	}
	want := VertexConfig{Project: "my-project", Location: "europe-west4", Model: "gemini-embedding-001", Dimensions: 1536}
	if got := l.Config.Embeddings.Vertex; got != want {
		t.Errorf("vertex = %+v, want %+v", got, want)
	}
}

func TestVertexHasNoEndpointOrCredentialSettings(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"endpoint", "base_url", "api_key", "credentials"} {
		file := writeFile(t, t.TempDir(), "extra.yaml", "embeddings:\n  vertex:\n    "+key+": x\n")
		if _, err := Load(Sources{ExtraFile: file}); err == nil || !strings.Contains(err.Error(), "embeddings.vertex."+key) {
			t.Errorf("%s: err = %v, want the unknown setting", key, err)
		}
	}
}

func TestVertexValidation(t *testing.T) {
	t.Parallel()
	const (
		project    = "embeddings.vertex.project: "
		location   = "embeddings.vertex.location: "
		model      = "embeddings.vertex.model: "
		dimensions = "embeddings.vertex.dimensions: "
		regions    = "regions such as us-central1, not global, us or eu"
		only       = "must be gemini-embedding-001, as gemini-embedding-2 and other models are not supported"
		lengths    = "must be from 128 to 3072"
	)
	type check struct {
		name string
		set  func(*VertexConfig)
		want []string
	}
	setProject := func(s string) func(*VertexConfig) { return func(v *VertexConfig) { v.Project = s } }
	setLocation := func(s string) func(*VertexConfig) { return func(v *VertexConfig) { v.Location = s } }
	setModel := func(s string) func(*VertexConfig) { return func(v *VertexConfig) { v.Model = s } }
	setDimensions := func(n int) func(*VertexConfig) { return func(v *VertexConfig) { v.Dimensions = n } }
	tests := []check{
		{"valid", func(*VertexConfig) {}, nil},
		{"domain scoped project", setProject("example.com:my-project"), nil},
		{"numeric project", setProject("123456789"), nil},
		{"long region", setLocation("northamerica-northeast1"), nil},
		{"fewest dimensions", setDimensions(128), nil},
		{"most dimensions", setDimensions(3072), nil},
		{"no project", setProject(""), []string{project, "must be set"}},
		{"no location", setLocation(""), []string{location, "must be set", regions}},
		{"no model", setModel(""), []string{model, only}},
		{"newer model", setModel("gemini-embedding-2"), []string{model, `"gemini-embedding-2"`, only}},
		{"other model", setModel("text-embedding-005"), []string{model, only}},
		{"too few dimensions", setDimensions(127), []string{dimensions, "127", lengths}},
		{"too many dimensions", setDimensions(3073), []string{dimensions, "3073", lengths}},
		{"zero dimensions", setDimensions(0), []string{dimensions, lengths}},
	}
	for _, p := range []string{"My-Project", "-project", "my_project", "a/b", "my project", "my-project\n", ":my-project", "example.com:", "a:b:c"} {
		tests = append(tests, check{"project " + p, setProject(p), []string{project, "is not a valid"}})
	}
	for _, l := range []string{"global", "us", "eu", "us-central1.evil.com", "evil.com/x", "us-central1/", "us-central1\n", "us-central1-a", "US-CENTRAL1", "us-central1:443", "user@us-central1"} {
		tests = append(tests, check{"location " + l, setLocation(l), []string{location, "is not a region", regions}})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v := validVertex()
			tc.set(&v)
			errs := v.validate(StorageConfig{Driver: StorageDriverSQLite})
			if tc.want == nil {
				if len(errs) != 0 {
					t.Fatal(errors.Join(errs...))
				}
				return
			}
			if len(errs) != 1 {
				t.Fatalf("got %d errors, want 1: %v", len(errs), errors.Join(errs...))
			}
			for _, want := range tc.want {
				if !strings.Contains(errs[0].Error(), want) {
					t.Errorf("error %q lacks %q", errs[0], want)
				}
			}
		})
	}
}

func TestVertexPostgresDimensions(t *testing.T) {
	t.Parallel()
	const unlisted = "is not listed in storage.postgres.vector_dimensions; add it there and run `ralph db migrate` (the Postgres store indexes at most 2000)"
	tests := []struct {
		name, driver string
		listed       []int
		dimensions   int
		want         string
	}{
		{"listed", StorageDriverPostgres, []int{768}, 768, ""},
		{"listed among others", StorageDriverPostgres, []int{768, 1536}, 1536, ""},
		{"unlisted", StorageDriverPostgres, []int{768}, 1536, "embeddings.vertex.dimensions: 1536 " + unlisted},
		{"nothing listed", StorageDriverPostgres, nil, 768, "embeddings.vertex.dimensions: 768 " + unlisted},
		{"longer than Postgres indexes", StorageDriverPostgres, []int{768}, 3072, "embeddings.vertex.dimensions: 3072 " + unlisted},
		{"sqlite ignores the list", StorageDriverSQLite, []int{768}, 3072, ""},
		{"out of range is reported once", StorageDriverPostgres, []int{768}, 64, "embeddings.vertex.dimensions: 64 is not valid; it must be from 128 to 3072"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v := validVertex()
			v.Dimensions = tc.dimensions
			errs := v.validate(StorageConfig{Driver: tc.driver, Postgres: PostgresConfig{VectorDimensions: tc.listed}})
			got := ""
			if err := errors.Join(errs...); err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVertexCheckedOnlyWithItsProvider(t *testing.T) {
	t.Parallel()
	const bad = "  vertex:\n    project: A/B\n    location: global\n    model: other\n    dimensions: 1\n"
	load := func(t *testing.T, body string) error {
		t.Helper()
		_, err := Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", body)})
		return err
	}
	for _, provider := range []string{"ollama", "none"} {
		for _, driver := range []string{StorageDriverSQLite, StorageDriverPostgres} {
			if err := load(t, "storage:\n  driver: "+driver+"\nembeddings:\n  provider: "+provider+"\n"+bad); err != nil {
				t.Errorf("provider %s, driver %s: %v", provider, driver, err)
			}
		}
	}

	err := load(t, "log:\n  level: loud\nembeddings:\n  provider: vertex\n"+bad)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{
		"log.level", "embeddings.vertex.project", "embeddings.vertex.location",
		"embeddings.vertex.model", "embeddings.vertex.dimensions",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}

	err = load(t, "storage:\n  driver: postgres\nembeddings:\n  provider: vertex\n  vertex:\n    project: p\n    location: us-central1\n    dimensions: 1536\n")
	if err == nil || !strings.Contains(err.Error(), "1536 is not listed in storage.postgres.vector_dimensions") {
		t.Errorf("postgres: err = %v", err)
	}
}
