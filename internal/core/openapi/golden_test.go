package openapi

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

// TestGolden converts every fixture and compares the result with its
// golden file (go test ./internal/core/openapi -update rewrites them).
func TestGolden(t *testing.T) {
	cases := []struct {
		file string
		opts Options
	}{
		{"petstore-2.0.json", Options{}},
		{"shop-3.0.yaml", Options{GuessSecrets: true}},
		{"shop-3.0.yaml", Options{ServerEnvironments: true}},
		{"events-3.1.yaml", Options{}},
		{"library-3.2.yaml", Options{}},
	}
	for _, tc := range cases {
		name := tc.file
		if tc.opts.ServerEnvironments {
			name += "-envs"
		}
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if !Detect(data) {
				t.Fatal("Detect = false")
			}
			f, err := Parse(data, tc.opts)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got, err := json.MarshalIndent(f, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, '\n')
			golden := filepath.Join("testdata", strings.TrimSuffix(name, filepath.Ext(tc.file))+".golden.json")
			if tc.opts.ServerEnvironments {
				golden = filepath.Join("testdata", strings.TrimSuffix(tc.file, filepath.Ext(tc.file))+"-envs.golden.json")
			}
			if *update {
				if err := os.WriteFile(golden, got, 0o644); err != nil { //nolint:gosec // test golden file
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden) //nolint:gosec // test golden file
			if err != nil {
				t.Fatalf("%v (run with -update)", err)
			}
			if string(got) != string(want) {
				t.Errorf("%s differs from the conversion (run go test ./internal/core/openapi -update and check the diff)", golden)
			}
		})
	}
}
