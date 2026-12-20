package openapi

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzParse checks that no input makes Parse panic or hang
// (go test ./internal/core/openapi -fuzz FuzzParse).
func FuzzParse(f *testing.F) {
	for _, name := range []string{"petstore-2.0.json", "shop-3.0.yaml", "events-3.1.yaml", "library-3.2.yaml"} {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add([]byte("openapi: 3.0.0\nx: &a [*a]\n"))
	f.Add([]byte(`{"openapi":"3.1.0","paths":{"/{a}":{"get":{"parameters":[{"$ref":"#"}]}}}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Parse(data, Options{GuessSecrets: true, ServerEnvironments: true})
	})
}
