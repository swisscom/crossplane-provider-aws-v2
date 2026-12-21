/*
Copyright 2026 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package generator

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnexportedInputFields(t *testing.T) {
	dir := t.TempDir()
	src := `package docdb

type noSmithyDocumentSerde struct{}

type CreateDBClusterInput struct {
	DBClusterIdentifier *string
	destinationRegion   *string

	noSmithyDocumentSerde
}

type CreateDBClusterOutput struct {
	resultMetadata *string
}
`
	if err := os.WriteFile(filepath.Join(dir, "api_op_CreateDBCluster.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := unexportedInputFields(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CreateDBClusterInput.DestinationRegion"}
	if !slices.Equal(got, want) {
		t.Errorf("unexportedInputFields() = %v, want %v", got, want)
	}
}

// TestResolveServiceModuleWithVendor checks that a vendor directory in the
// provider, where go list leaves out module directories, doesn't stop the
// module from being resolved.
func TestResolveServiceModuleWithVendor(t *testing.T) {
	const mod = "github.com/aws/aws-sdk-go-v2/service/servicecatalog"
	repo := filepath.Join("..", "..", "..")
	sum, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Skipf("no go.sum of the provider: %v", err)
	}
	cmd := exec.Command("go", "list", "-mod=mod", "-m", "-f", "{{.Version}} {{.Dir}}", mod)
	cmd.Dir = repo
	out, err := cmd.Output()
	want := strings.Fields(string(out))
	if err != nil || len(want) != 2 {
		t.Skipf("%s not in the module cache: %v", mod, err)
	}
	m := module{Version: want[0], Dir: want[1]}

	dir := t.TempDir()
	gomod := "module example.com/provider\n\ngo 1.24\n\nrequire " + mod + " " + m.Version + "\n"
	modules := "# " + mod + " " + m.Version + "\n## explicit\n"
	for name, content := range map[string]string{"go.mod": gomod, "go.sum": string(sum), "vendor/modules.txt": modules} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")

	o := Options{Service: "servicecatalog", OutputDir: dir}
	if err := ResolveServiceModule(&o); err != nil {
		t.Fatalf("ResolveServiceModule(...): %v", err)
	}
	if o.ServiceSDKDir != m.Dir || o.ServiceSDKVersion != m.Version {
		t.Errorf("ResolveServiceModule(...): dir %q version %q, want %q %q", o.ServiceSDKDir, o.ServiceSDKVersion, m.Dir, m.Version)
	}
}
