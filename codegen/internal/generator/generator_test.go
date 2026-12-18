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
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRunServiceCatalog generates the servicecatalog fixture and checks the
// shape of the output. The AWS API model is fetched once and cached.
func TestRunServiceCatalog(t *testing.T) {
	out := t.TempDir()
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = t.TempDir()
	}
	o := Options{
		Service:           "servicecatalog",
		OutputDir:         out,
		GeneratorConfig:   filepath.Join("..", "..", "testdata", "servicecatalog", "generator-config.yaml"),
		APIVersion:        "v1alpha1",
		ServiceSDKVersion: "v1.47.1",
		ModelName:         "service-catalog",
		CacheDir:          filepath.Join(cacheDir, "provider-aws-v2-codegen"),
		TemplateDir:       filepath.Join("..", "..", "templates"),
	}
	var warnings []string
	o.Warn = func(w string) { warnings = append(warnings, w) }
	if err := Run(context.Background(), o); err != nil {
		if strings.Contains(err.Error(), "fetch") {
			t.Skipf("AWS API model not available: %v", err)
		}
		t.Fatal(err)
	}

	want := map[string][]string{
		"apis/servicecatalog/v1alpha1/zz_provisioned_product.go": {
			"type ProvisionedProduct struct",
			"xpv2.ManagedResourceSpec",
			"+kubebuilder:resource:scope=Namespaced",
			"Region string",
		},
		"apis/servicecatalog/v1alpha1/custom_types.go": {"type CustomProvisionedProductParameters struct{}"},
		"internal/controller/servicecatalog/provisionedproduct/zz_controller.go": {
			"func SetupGated(",
			"DescribeProvisionedProduct(context.Context, *svcsdk.DescribeProvisionedProductInput, ...func(*svcsdk.Options))",
			"svcsdk.NewFromConfig(cfg)",
			"configure func(ctrl.Manager, controller.Options) ([]option, []managed.ReconcilerOption, error)",
		},
		"internal/controller/servicecatalog/provisionedproduct/zz_conversions.go": {
			"func GenerateDescribeProvisionedProductInput(",
			"func GenerateProvisionProductInput(",
			"func GenerateUpdateProvisionedProductInput(",
			"func GenerateTerminateProvisionedProductInput(",
			`ae.ErrorCode() == "ResourceNotFoundException"`,
		},
		"internal/controller/servicecatalog/zz_setup.go": {"provisionedproduct.SetupGated"},
		"internal/clients/servicecatalog/fake/zz_fake.go": {
			"type MockClient struct",
			"func(context.Context, *svcsdk.DescribeProvisionedProductInput) (*svcsdk.DescribeProvisionedProductOutput, error)",
			"func (m *MockClient) TerminateProvisionedProduct(ctx context.Context",
			`m.record("ProvisionProduct", in)`,
		},
		"internal/controller/zz_services.go": {"servicecatalog.SetupGated"},
		"apis/zz_services.go":                {"servicecatalogv1alpha1.SchemeBuilder.AddToScheme"},
	}
	// The fixture is the generator config of provider-aws, which has both
	// mistakes Warnings finds.
	for _, w := range []string{
		"ProvisionedProduct: GenerateProvisionedProduct sets no field from DescribeProvisionedProduct; its output has several members (CloudWatchDashboards, ProvisionedProductDetail)",
		"ProvisionedProduct: fields.LastProductID is never set from DescribeProvisionedProduct.ProvisionedProductDetail.ProductId; use the AWS member name ProductId",
	} {
		if !slices.ContainsFunc(warnings, func(got string) bool { return strings.HasPrefix(got, w) }) {
			t.Errorf("warnings %q don't contain %q", warnings, w)
		}
	}

	for path, snippets := range want {
		b, err := os.ReadFile(filepath.Join(out, path))
		if err != nil {
			t.Errorf("missing %s: %v", path, err)
			continue
		}
		for _, s := range snippets {
			if !strings.Contains(string(b), s) {
				t.Errorf("%s does not contain %q", path, s)
			}
		}
		if strings.Contains(string(b), "github.com/aws/aws-sdk-go/") {
			t.Errorf("%s imports AWS SDK v1", path)
		}
	}
}

// TestUpdateIsCreateOperation checks a kind whose create and update operation
// is the same (cloudwatchlogs ResourcePolicy, PutResourcePolicy): the input
// generator and the Client method must exist once.
func TestUpdateIsCreateOperation(t *testing.T) {
	out := generate(t, "cloudwatchlogs")
	dir := filepath.Join(out, "internal", "controller", "cloudwatchlogs", "resourcepolicy")
	for file, decl := range map[string]string{
		"zz_conversions.go": "func GeneratePutResourcePolicyInput(",
		"zz_controller.go":  "\tPutResourcePolicy(context.Context",
	} {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(b), decl); n != 1 {
			t.Errorf("%s: %q occurs %d times, want 1", file, decl, n)
		}
	}
}

// TestNoFake checks that fake: false in codegen.yaml skips the fake client.
func TestNoFake(t *testing.T) {
	out := t.TempDir()
	if err := os.MkdirAll(filepath.Join(out, "apis", "servicecatalog"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "apis", "servicecatalog", "codegen.yaml"), []byte("fake: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = t.TempDir()
	}
	o := Options{
		Service:           "servicecatalog",
		OutputDir:         out,
		GeneratorConfig:   filepath.Join("..", "..", "testdata", "servicecatalog", "generator-config.yaml"),
		APIVersion:        "v1alpha1",
		ServiceSDKVersion: "v1.47.1",
		ModelName:         "service-catalog",
		CacheDir:          filepath.Join(cacheDir, "provider-aws-v2-codegen"),
		TemplateDir:       filepath.Join("..", "..", "templates"),
		Warn:              func(string) {},
	}
	if err := Run(context.Background(), o); err != nil {
		if strings.Contains(err.Error(), "fetch") {
			t.Skipf("AWS API model not available: %v", err)
		}
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "internal", "clients", "servicecatalog", "fake", "zz_fake.go")); !os.IsNotExist(err) {
		t.Errorf("zz_fake.go generated with fake: false (stat error: %v)", err)
	}
}
